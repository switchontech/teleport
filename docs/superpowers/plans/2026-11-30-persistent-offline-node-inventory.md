# Persistent Offline Node Inventory Implementation Plan

> **For agentic workers:** Execute the tasks in order. Keep this feature limited to the offline-node inventory; do not change join-token policy or add an inventory service, database, dependency, flag, migration, or backfill job.

**Goal:** Retain a privacy-minimized record for SSH nodes Auth has observed recently and show it in SSH Resources views that include nodes when the live heartbeat is gone. Offline rows are grey, explicitly `Offline`, and cannot be connected to.

**Architecture:** Live `nodes/<namespace>/<id>` presence remains the sole source of connection/routing data and keeps its existing 10-minute TTL. After a successful live node upsert, Auth best-effort upserts a separate, sanitized inventory record with a backend TTL long enough to guarantee at least 90 days of retention while refreshing unchanged records no more than daily. A shared `UnifiedResourceCache` extension watches and B-Tree-indexes both live nodes and inventory records once per Auth server; resource requests that include nodes merge them by node name, returning the live resource when present and the sanitized record marked offline otherwise. It still applies filtering, RBAC, requestability, pinning, sorting, and pagination for each caller at response time.

**Storage:** The default Teleport backend remains the deployment backend (SQLite here). Store only `kind/version`, node metadata name and namespace, hostname, subkind, and an evaluated label map. Do not store an address, peer/public address, credentials, dynamic-label command definitions, CA rotation, tunnel/relay/proxy state, cloud metadata, GitHub metadata, component features, scope, or any other connection/live-state fields. The record's backend expiry is internal retention metadata, not a field exposed by the API.

## Non-negotiable behavior

- A record is retained for at least 90 days and at most 91 days after its last successful inventory observation. A successful node upsert refreshes the expiry at most once per 24 hours when the sanitized content is unchanged; a material sanitized-content change writes immediately. Each write sets expiry to `now + 91 days`, and the one-day refresh threshold preserves the 90-day minimum without writing every heartbeat.
- The inventory maintenance happens only after the live upsert succeeds. It may perform an inventory read and an occasional write; a read, marshal, or write failure is logged/metriced but never turns a successful live registration into an error or rolls back its heartbeat.
- There is no rollout backfill. Connected nodes appear on their next upsert; nodes already disconnected during deployment can be absent until they reconnect. This is accepted.
- Do not rotate, replace, create, revoke, or otherwise modify the existing permanent node join token in this feature.
- `IncludeOfflineNodes` is opt-in and valid when nodes are among the requested Unified Resources kinds. Ordinary `GetNodes`, `ListResources`, `tsh ls`, SSH target resolution/routing, and access-request selection remain live-only.
- An inventory result never bypasses label RBAC. It must not leak a denied node through result count, next page key, text/predicate search, pins, requestability, or errors.
- For the same name, a live node wins over its inventory record and is returned with its current live fields and `offline=false`; inventory-only nodes are returned with the sanitized fields and `offline=true`. Only the latter are non-connectable.
- A built-in `RoleNode` identity may upsert only the node whose name equals its authenticated host ID, whether its identity is scoped or legacy/unscoped. Existing namespace/scope checks continue to apply.

## Scope and likely files

- `api/proto/teleport/legacy/client/proto/authservice.proto`, generated `api/client/proto/authservice.pb.go`, `api/types/resource.go`, `lib/services/unified_resource.go`, `api/client/client.go`: opt-in request and offline response bit.
- `lib/auth/auth_with_roles.go` and its tests: unconditionally bind a `RoleNode` caller's upsert name to its certificate identity; select the cache-backed inventory path and run final per-user RBAC.
- `lib/services/presence.go`, `lib/services/local/presence.go`, `lib/services/local/events.go`, and local presence/event tests: sanitized TTL records, backend deletion/expiry, and an internal watch source.
- `lib/services/unified_resource.go` and tests; `lib/auth/auth.go`, `lib/service/service.go`, `lib/auth/authtest/authtest.go`, and auth fixtures: add the inventory collection to the existing UnifiedResourceCache/B-Tree/watch lifecycle rather than scanning SQLite for each user request.
- `lib/web/apiserver.go`, `lib/web/ui/server.go`, their tests, and `web/packages/{teleport,shared}/...`: request offline-node inventory whenever the view includes nodes, carry `offline`, grey the row/card, and disable Connect.
- `docs/pages/zero-trust-access/management/diagnostics/monitoring.mdx`: document the retention and operational limits.

## Task 1: Close the node-heartbeat identity gap first

**Files:**
- Modify: `lib/auth/auth_with_roles.go`
- Test: `lib/auth/auth_with_roles_test.go`

- [ ] Add failing table cases for a `RoleNode` certificate trying to upsert another node name: one legacy/unscoped caller and one scoped caller. Both must receive `AccessDenied`; the matching host ID succeeds. Retain the existing differing-scope rejection.
- [ ] In `ServerWithRoles.UpsertNode`, derive the caller host ID and enforce `s.GetName() == callerID` whenever `a.hasBuiltinRole(types.RoleNode)` is true. Do this outside the current `agentScope != ""` block; keep the scope comparison conditional on a scope being present.
- [ ] Run:

  ```bash
  go test ./lib/auth -run 'Test.*UpsertNode.*(RoleNode|Node)' -count=1
  ```

**Acceptance:** A legacy RoleNode cannot overwrite another node's live heartbeat or inventory source record. No token configuration or rotation is touched.

## Task 2: Define the explicit offline-inventory API bit

**Files:**
- Modify: `api/proto/teleport/legacy/client/proto/authservice.proto`
- Generate: `api/client/proto/authservice.pb.go`
- Modify: `api/types/resource.go`, `lib/services/unified_resource.go`, `api/client/client.go`
- Test: `lib/services/unified_resource_test.go`, `api/client/client_test.go`

- [ ] Add `IncludeOfflineNodes` to `ListUnifiedResourcesRequest` using an unused field number and `Offline` to `PaginatedResource` using an unused field number. Document that the request is valid when the effective resource kinds include nodes and remains opt-in.
- [ ] Carry `Offline` through `types.EnrichedResource`, `services.MakePaginatedResource(s)`, and client conversion. Preserve zero-value compatibility: older Auth servers ignore the request bit and return only live nodes; older Web clients ignore the response bit.
- [ ] Write the focused transport tests before implementation, then regenerate rather than hand-editing protobuf output:

  ```bash
  make grpc
  go test ./lib/services ./api/client -run 'Test.*(Offline|EnrichedResource|PaginatedResource)' -count=1
  ```

**Acceptance:** The bit has no effect unless explicitly set on a request whose effective kinds include nodes, and cannot make ordinary node callers see inventory data.

## Task 3: Add bounded, sanitized, expiring storage

**Files:**
- Modify: `lib/services/presence.go`, `lib/services/local/presence.go`
- Test: `lib/services/local/presence_test.go`

- [ ] Add Auth-internal (not public client) `GetNodeInventory` and `UpsertNodeInventory` contracts and a separate `node_inventory/<namespace>/<node-name>` backend prefix. Validate the default namespace as node presence does.
- [ ] Build the inventory value explicitly from a `types.Server`, rather than deep-copying `ServerV2`: `KindNode`, V2, metadata name/namespace, evaluated labels (`GetAllLabels()` materialized as static labels), hostname, and subkind only. Clear resource expiry/revision before marshaling. Add a unit assertion that all forbidden `ServerSpecV2` fields are empty and dynamic-label definitions cannot be recovered.
- [ ] When `UpsertNodeInventory` is invoked after a successful live upsert, read the existing inventory item. Skip its write only when the sanitized value is equal and its expiry is more than 90 days away (one-day refresh window); otherwise write the sanitized value with `Expires: now + 91 days`. Use the service/backend clock injected by the test harness rather than wall-clock sleeps. This guarantees at least 90 days after the final observed heartbeat while keeping unchanged writes to at most daily.
- [ ] Call this inventory method best-effort from `auth.Server.UpsertNode` only after `Services.UpsertNode` succeeds: log/metric failure and return the live lease unchanged. The plan must not claim zero added latency.
- [ ] Implement `GetNodeInventory` with the same deterministic unmarshal/order conventions as `GetNodes`, but never reuse it from public `GetNodes` or `ListResources`.
- [ ] Define deletion precisely:
  - `DeleteNode(namespace, name)` deletes both the live presence key and the matching inventory key. Missing one side is harmless; missing both is `NotFound`; any other backend failure is returned (so a partially completed delete is never reported as success).
  - `DeleteAllNodes(namespace)` range-deletes both prefixes. It returns an error if either deletion fails; it does not silently leave durable records behind. It is an explicit administrative delete, not TTL behavior.
  - Live-heartbeat expiry deletes only the live key. Inventory backend expiry independently deletes the sanitized record at its 91-day backend expiry; neither expiry invokes explicit-delete logic.
- [ ] Test: initial write; unchanged heartbeats do not rewrite before one day; changed hostname/subkind/evaluated labels do rewrite immediately; expiry refreshes after one day; the record survives 90 days after the final observation and is gone by day 91; inventory backend expiry removes only the inventory value; inventory backend read/write failure leaves live `UpsertNode` successful; and single/delete-all semantics above.

Run:

```bash
go test ./lib/services/local -run 'Test(NodeInventory|.*Delete.*Node|.*UpsertNode)' -count=1
```

**Acceptance:** Stored data is strictly minimal and automatically bounded. A failure to retain history never degrades availability of a live node.

## Task 4: Cache and merge inventory once per Auth server

**Files:**
- Modify: `lib/services/unified_resource.go`, `lib/services/local/events.go`
- Modify: `lib/auth/auth.go`, `lib/service/service.go`, `lib/auth/authtest/authtest.go`
- Test: `lib/services/unified_resource_test.go`, `lib/services/local/events_test.go`, `lib/auth/auth_test.go`

- [ ] Extend the shared `UnifiedResourceCache` with a dedicated node-inventory collection/source using its existing watcher, locking, clone, B-Tree sort, and fake-pagination machinery. Add an internal inventory watch/parser rooted at `node_inventory`; it must be separate from `nodes` so an inventory event can never enter the live-node collection.
- [ ] Initialize that collection/cache alongside the existing `UnifiedResourceCache` in production startup and Auth test setup. It fetches inventory once on cache initialization and remains current from backend events; no user request may call `GetRange`/SQLite to construct its result.
- [ ] Add cache helpers that merge node inventory into node-only and mixed resource listings before filtering/pagination. They must clone returned values, overlay the live node over the same inventory name, strip inventory backend expiry/revision, and annotate only an inventory-only result as offline. Reuse the cache's existing B-Tree ordering and cursor rules; do not hand-sort an unbounded per-request slice.
- [ ] Test cache initialization, inventory put/delete/TTL-delete watch events, live-over-inventory precedence, cursor stability across online/offline results, and that concurrent calls use the populated cache without a backend list.

Run:

```bash
go test ./lib/services ./lib/services/local ./lib/auth -run 'Test.*(UnifiedResourceCache|NodeInventory|InventoryWatch)' -count=1
```

**Acceptance:** The storage backend is watched/indexed centrally, while authorization remains deliberately outside the shared cache and is evaluated per request/user.

## Task 5: Select the cached inventory path with final RBAC

**Files:**
- Modify: `lib/auth/auth_with_roles.go`
- Test: `lib/auth/auth_with_roles_test.go`

- [ ] Validate `IncludeOfflineNodes` before listing: after deduplication/defaulting, reject it unless the effective requested kinds include `node`. Unscoped `ServerWithRoles` uses the cache helper for node-only, mixed, and default requests that opt in.
- [ ] Pass every merged candidate through the existing `unifiedResourceLister.canList`, including labels, predicate/text filtering, search/preview-as roles, and requestability. Then apply the existing pinning, sort, page limit, and next-key behavior. Do not cache user-specific visibility or requestability.
- [ ] Make the scoped API reject `IncludeOfflineNodes` explicitly until its separately-scoped inventory behavior is designed; never silently return a live-only answer to an opt-in request.
- [ ] Test an allowed user sees a live node plus a snapshot-only node; a label-denied user sees neither the resource nor a count/page/search/pin side channel; a matching live node has current live fields and `Offline=false`; a snapshot-only node is `Offline=true`; predicate/text/sort/pinning/requestability/pagination work across both; invalid kind combinations and scoped requests fail.

Run:

```bash
go test ./lib/auth -run 'Test.*(ListUnified.*Node.*Inventory|Offline|UpsertNode)' -count=1
```

**Acceptance:** Offline inventory is display-only and has the same user-facing authorization result as a live node in every opted-in resource view.

## Task 6: Opt in the SSH Resources UI and remove Connect

**Files:**
- Modify: `lib/web/apiserver.go`, `lib/web/ui/server.go`
- Modify: `web/packages/teleport/src/services/nodes/{types.ts,makeNode.ts}`
- Modify: `web/packages/shared/components/UnifiedResources/{types.ts,shared/viewItemsFactory.ts,ListView/ResourceListItem.tsx,CardsView/ResourceCard.tsx}`
- Modify: `web/packages/teleport/src/UnifiedResources/ResourceActionButton.tsx`
- Test: adjacent Go/TypeScript tests and existing node fixtures

- [ ] In `makeUnifiedResourceRequest`, set `IncludeOfflineNodes=true` after normalization proves the requested kinds include nodes, including default All Resources.
- [ ] Add `offline` to the node DTO and parser. Keep `/nodes` and all legacy node endpoints live-only.
- [ ] An offline node displays `Offline` in rows/cards, uses the existing muted/grey presentation, and has no Connect action. Preserve allowed labels, search, pinning, selection, and copy affordances; do not show address or connection details from inventory data. Auto-refresh must replace the row with the live overlay and restore Connect without duplication.
- [ ] Test node-only, mixed, and default All Resources request modes; DTO parse; offline copy/muted class; absent Connect; and the online-to-offline-to-online transition.

Run:

```bash
go test ./lib/web ./lib/web/ui -run 'Test.*(UnifiedResource|Offline|Node)' -count=1
pnpm test web/packages/teleport/src/services/nodes/nodes.test.ts web/packages/shared/components/UnifiedResources/shared/viewItemsFactory.test.tsx web/packages/teleport/src/UnifiedResources/ResourceActionButton.test.tsx --runInBand
pnpm type-check
```

**Acceptance:** The UI makes offline status and non-connectability obvious without widening any other resource view.

## Task 7: Documentation, rollout, and final regression proof

**Files:**
- Modify: `docs/pages/zero-trust-access/management/diagnostics/monitoring.mdx`
- Verify: all files above

- [x] Document that resource views including nodes can retain only nodes successfully observed after rollout, retain them for 90–91 days after the last observation because unchanged expiry is refreshed at most daily, cannot report why a node is absent/offline, and never supply a route. State that the permanent join token is unchanged.
- [x] Document the operational deletion rule: an authorized single-node delete removes its inventory record; `DeleteAllNodes` removes every live and inventory record in that namespace; backend expiry is automatic and distinct from those administrative deletes.
- [ ] Roll out with no backfill or migration. Verify a connected node appears after its next heartbeat/upsert. Accept that already-disconnected nodes are absent. Monitor inventory-write failures separately; they do not block node registration.
- [ ] Run:

  ```bash
  make protos-up-to-date
  go test ./api/client ./lib/services ./lib/services/local ./lib/auth ./lib/web ./lib/web/ui -run 'NodeInventory|Offline|UnifiedResources|MakePaginatedResource|MakeServer|UpsertNode' -count=1
  git diff --check
  git status --short
  ```

- [ ] Manually verify: two live nodes appear/connect; stop one past the live presence TTL and refresh to see its grey Offline row with Connect disabled; confirm `tsh ls` and routing omit it; restart it and confirm the same row becomes live with current fields; explicitly delete it and confirm the inventory row disappears; use a test clock to confirm it survives 90 days after its final observation and is removed by day 91.

Verification notes (2026-11-30): the focused Go regression passed for
`./api/client`, `./lib/services`, `./lib/services/local`, `./lib/auth`,
`./lib/web`, and `./lib/web/ui`; the focused Jest suite (49 tests) and
`pnpm type-check` passed; `gofmt -d` and `git diff --check` produced no output.
`make protos-up-to-date` was not verifiable because it intentionally refuses a
worktree with unstaged changes. Rollout and browser/manual checks were not run.

## Risks and mitigations

- A backend/cache watcher outage can make the display lag or temporarily stale. Reuse the cache's existing stale/initialization behavior; never fall back to a per-user SQLite scan, and never use a stale inventory record for routing.
- Inventory maintenance is deliberately best effort. A failed read/write can shorten retained history, but cannot reject a node heartbeat; the next successful upsert restores the record.
- Deleting two backend keys/ranges is not an all-or-nothing backend transaction. Return any failure, log it, and require retry rather than reporting that the administrative delete completed.
- Sanitization mistakes could retain connection or cloud data. Keep the explicit-constructor and negative-field tests as the release gate; do not evolve it into a copied live `ServerV2` snapshot.

## Explicitly deferred

- Backfilling nodes that were already absent at deployment, audit-log reconstruction, and importing from CMDB/cloud/MDM.
- Last-seen display, offline-duration sorting, fleet-health dashboards, bulk cleanup controls, alerts, and reason-of-offline detection.
- Offline entries in `tsh ls`, access-request resource selection, routing, or SSH target resolution.
- Join-token rotation or any change to the deployment's permanent token.
