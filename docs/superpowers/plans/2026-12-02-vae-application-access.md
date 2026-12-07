# VAE Application Access Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build a server-side PM/super-admin workflow that grants one VAE user temporary access to exactly one Linux noVNC Teleport application and no other resource.

**Architecture:** Extend the existing OSS `rent-a-root` Access Request pattern with an exact, server-recognized VAE app workflow. The approved request carries one `KindApp` resource ID and one internal temporary role; the existing app-session certificate propagation, resource-ID checker, connection monitor, and lock watcher enforce isolation, TTL, and revocation. A narrow Web API and React page expose only the inputs PM is allowed to choose.

**Tech Stack:** Go, Teleport Access Requests/RBAC/backend atomic writes, React/TypeScript, Jest, Go `testing`/`testify`, YAML role resources.

**Spec:** `docs/superpowers/specs/2026-12-02-vae-application-access.md`

## Global Constraints

- This workflow is server-side; leave unrelated VS/deployment edits untouched. Existing `deploy/vs` working-tree changes are not a sign-off blocker (user clarification).
- Local/root cluster only; reject leaf or caller-supplied cluster identifiers.
- `vae` users have no permanent access beyond the `vae` role.
- `pm` receives no generic user, role, access-request, lock, or app-session mutation permission.
- Eligible apps must have `env: plant` and a non-empty `vs-id`; the server loads and validates the resource.
- Exactly one unconstrained `KindApp` resource ID per grant.
- One pending or approved VAE grant per VAE username, enforced atomically across Auth Service instances.
- TTL range is 5 minutes to 3 hours, fixed at grant creation plus the selected duration independently of PM identity expiry, PM/VAE logout, or VS downtime. The countdown never pauses or restarts; explicit revocation can end access early.
- Grant and revoke require existing admin-action MFA verification.
- Early revocation order is: access-request lock, denied request state, application-session deletion.
- Existing Teleport audit events are used; no credentials, cookies, certificates, or VNC contents are logged.

## Review Focus

- Two PMs grant different apps concurrently: exactly one request is persisted and the other receives conflict.
- A crafted request changes role, annotation, resource kind, cluster, constraints, TTL, or target user: Auth rejects it independently of the Web handler.
- A VAE manually requests the temporary role or receives it statically: request/certificate issuance is denied.
- An active App A identity lists or opens App B or any node: App B is filtered/403 and node results are empty.
- Revocation or TTL expiry occurs while noVNC WebSocket is active: the connection closes and cannot reconnect.

---

## File map

- `constants.go`: exact workflow names, annotations, role names, and TTL bounds.
- `deploy/server/roles/{vae,pm,vae-app-access}.yaml`: permanent marker roles and guarded temporary app role.
- `deploy/server/roles/roles_test.go`: role-level negative authorization assertions.
- `lib/services/local/dynamic_access.go`: private per-user atomic claim and lifecycle.
- `lib/services/local/dynamic_access_test.go`: concurrent-create and claim-release tests.
- `lib/auth/auth.go`: authoritative workflow validation and certificate TTL/resource binding.
- `lib/auth/auth_with_roles.go`: manager authorization exception, MFA gate, and revocation lock.
- `lib/auth/{access_request_test.go,rent_a_root_test.go}`: VAE workflow creation/certificate/OSS-gate tests without weakening root access.
- `lib/web/vae_access.go`: narrow DTOs, catalog, grant, list, mine, and revoke handlers.
- `lib/web/vae_access_test.go`: HTTP boundary and authorization tests.
- `lib/web/apiserver.go`: guarded route registration.
- `lib/web/ui/usercontext.go` and `lib/web/ui/usercontext_test.go`: opaque PM/VAE capabilities for UI routing.
- `web/packages/teleport/src/config.ts`: VAE API and page routes.
- `web/packages/teleport/src/services/vaeAccess/{types.ts,vaeAccess.ts,vaeAccess.test.ts}`: typed browser client.
- `web/packages/teleport/src/VaeAccess/{VaeAccess.tsx,VaeAccess.test.tsx,ActivateVaeAccess.tsx,ActivateVaeAccess.test.tsx}`: PM grant page and VAE activation action.
- `web/packages/teleport/src/{features.tsx,features.test.ts,teleportContext.tsx,types.ts}`: capability-gated routes/navigation.
- `lib/srv/app/server_test.go`: direct App B denial and live-connection regression coverage.
- `docs/pages/enroll-resources/application-access/vae-access.mdx`: operator setup, limits, and security behavior.

### Task 1: Lock the role and workflow contracts

**Files:**
- Modify: `constants.go`
- Create: `deploy/server/roles/vae.yaml`
- Create: `deploy/server/roles/pm.yaml`
- Create: `deploy/server/roles/vae-app-access.yaml`
- Modify: `deploy/server/roles/roles_test.go`

**Interfaces:**
- Produces: `VAEBaseRole`, `VAEManagerRole`, `VAEAppAccessRequestRole`, `VAEAccessWorkflowAnnotationKey`, `VAEAccessWorkflowAnnotationValue`, `VAEAccessMinDuration`, `VAEAccessMaxDuration`, and `IsVAEAppAccessRequest(roles, systemAnnotations)`.
- Produces: static role resources consumed by Auth validation and deployment `apply-roles.sh`.

- [ ] **Step 1: Write failing role-contract tests**

Add tests asserting that `vae` and `pm` grant no logins, node labels, app labels, or generic mutation rules; `vae-app-access` grants only `env: plant` apps plus app-server list/read, has a 3-hour maximum, enables `disconnect_expired_cert`, and grants no SSH login/node labels.

- [ ] **Step 2: Run the role tests and verify failure**

Run: `go test ./deploy/server/roles -run 'Test(VAE|PM|RoleYAML)' -count=1`

Expected: FAIL because the constants and role YAML files do not exist.

- [ ] **Step 3: Add the exact workflow constants and helper**

Use values `vae`, `pm`, `vae-app-access`, annotation `switchon.io/access-workflow: vae-app-access`, minimum `5m`, and maximum `3h`. `IsVAEAppAccessRequest` returns true only for the single temporary role and exactly two system annotations: the workflow marker and `switchon.io/vae-access-ttl-minutes`, a canonical integer from 5 through 180. The Web API constructs these; the browser supplies only the requested duration, never annotations.

- [ ] **Step 4: Add the three minimal role YAML files**

Keep `vae` and `pm` permissions empty. Configure only the temporary role with eligible app labels, app-server list/read, bounded TTL, and certificate-expiry disconnect.

- [ ] **Step 5: Run tests**

Run: `go test ./deploy/server/roles -count=1`

Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add constants.go deploy/server/roles
git commit -m "feat: define guarded VAE application roles"
```

### Task 2: Enforce one active grant atomically

**Files:**
- Modify: `lib/services/local/dynamic_access.go`
- Modify: `lib/services/local/dynamic_access_test.go`

**Interfaces:**
- Consumes: `teleport.IsVAEAppAccessRequest` and VAE duration constants from Task 1.
- Produces: `vaeAppClaim(req types.AccessRequest) (backend.Key, time.Time, bool)` keyed by local cluster plus VAE username, deliberately excluding app name so one user cannot hold App A and App B grants concurrently.
- Produces: atomic claim creation and denial release integrated into `CreateAccessRequestV2` and `SetAccessRequestState`.

- [ ] **Step 1: Write the concurrent-grant failing test**

Add `Test_DynamicAccessService_VAEAppClaimIsAtomic`: concurrently create App A and App B requests for the same VAE user; assert one success, one `AlreadyExists`, and one stored request.

- [ ] **Step 2: Add claim lifecycle failing tests**

Assert that another VAE user may receive a grant, denial releases the claim, natural expiry permits a new grant, an approved grant retains the claim until access expiry, and malformed/non-VAE requests never create private claims.

- [ ] **Step 3: Run focused tests and verify failure**

Run: `go test ./lib/services/local -run 'VAEApp' -count=1`

Expected: FAIL because no VAE claim exists.

- [ ] **Step 4: Implement the private claim by following the existing rent-a-root atomic-write pattern**

Use a new private prefix `vae_app_claims`; hash length-prefixed cluster and username components; store the request ID as the claim value; use backend revision conditions for stale-claim replacement. Do not expose the claim as a Teleport resource.

- [ ] **Step 5: Integrate denial release without changing generic denial-wins behavior**

Release only the claim whose stored request ID matches the denied request. Preserve request and claim update atomicity.

- [ ] **Step 6: Run focused and package tests**

Run: `go test ./lib/services/local -run 'RentARoot|VAEApp' -count=1`

Expected: PASS, proving the new workflow did not weaken the existing root workflow.

- [ ] **Step 7: Commit**

```bash
git add lib/services/local/dynamic_access.go lib/services/local/dynamic_access_test.go
git commit -m "feat: enforce one active VAE app grant"
```

### Task 3: Authorize only exact PM-created grants

**Files:**
- Modify: `lib/auth/auth.go`
- Modify: `lib/auth/auth_with_roles.go`
- Modify: `lib/auth/access_request_test.go`
- Modify: `lib/auth/rent_a_root_test.go`

**Interfaces:**
- Consumes: workflow constants and exact-shape helper from Task 1.
- Produces: `validateVAEAppAccessRequestCreation(ctx, req, callerIdentity) error`.
- Produces: `vaeAppResource(req) (types.ResourceAccessID, bool, error)` and `validatedVAEAppCertificateExpiry(...)` used during certificate generation.
- Produces: a narrowly scoped `CreateAccessRequestV2` authorization exception for callers whose static roles contain exactly `pm` or `super-admin`, still guarded by `AuthorizeAdminAction()`.

- [ ] **Step 1: Write a table-driven failing creation-validation test**

Cover valid PM and super-admin requests plus rejection of: VAE self-request, unrelated caller, non-`vae` target, target with any additional permanent role, remote cluster, zero/two/wildcard resources, non-App kind, constraints, subresource, ineligible labels, missing app, wrong role/annotation, TTL below 5 minutes, TTL above 3 hours. Verify a valid grant retains its selected duration even when the PM identity expires sooner.

- [ ] **Step 2: Write failing certificate tests**

Assert that an approved exact request creates a TLS identity containing only the one App resource ID, temporary role, request ID, and expiry. Assert static `vae-app-access`, mismatched persisted resource, expired/denied request, or multiple VAE request IDs cannot produce a certificate.

- [ ] **Step 3: Run focused Auth tests and verify failure**

Run: `go test ./lib/auth -run 'VAEApp|OSSRoleFeatureSupport' -count=1`

Expected: FAIL because VAE special-case validation is absent.

- [ ] **Step 4: Add the exact special-workflow validation path**

Detect the exact server annotation and role before generic request validation. For this workflow only, validate caller/target/resource/labels/TTL directly, set creation and approval times from the Auth clock, validate the requested duration is 5 minutes through 3 hours and compute expiry as creation time plus that duration, and reject rather than normalize any structurally invalid request.

- [ ] **Step 5: Add the narrow ServerWithRoles authorization exception**

Permit creation for another user only when the request has the exact VAE shape and the caller's static role set contains `pm` or `super-admin`. Require admin-action MFA; reject callers currently using another access request. Do not grant generic `access_request:create` to `pm`.

- [ ] **Step 6: Bind certificate issuance to the stored request**

At certificate generation, reload the approved request, compare the exact App resource ID and target user, cap `NotAfter` at grant expiry, populate `AllowedResourceAccessIDs`, and reject the temporary role when no valid request is active. Preserve the existing rule that app-session certificates are apps-only.

- [ ] **Step 7: Extend the OSS feature gate only for the exact VAE workflow**

Mirror the rent-a-root exception: any extra role, annotation, resource, or malformed shape continues to require Enterprise and fails in OSS.

- [ ] **Step 8: Run Auth tests**

Run: `go test ./lib/auth -run 'RentARoot|VAEApp|OSSRoleFeatureSupport' -count=1`

Expected: PASS.

- [ ] **Step 9: Commit**

```bash
git add lib/auth/auth.go lib/auth/auth_with_roles.go lib/auth/access_request_test.go lib/auth/rent_a_root_test.go
git commit -m "feat: authorize exact VAE app access grants"
```

### Task 4: Implement revocation that terminates noVNC

**Files:**
- Modify: `lib/auth/auth_with_roles.go`
- Modify: `lib/auth/auth_with_roles_test.go`
- Modify: `lib/srv/app/server_test.go`

**Interfaces:**
- Consumes: exact VAE request recognition from Tasks 1 and 3.
- Produces: access-request lock `vae-app-access-<requestID>` lasting through the latest possible certificate expiry.
- Relies on: existing App `ConnectionMonitor`, `LockWatcher`, and `disconnect_expired_cert` behavior.

- [ ] **Step 1: Write a failing early-revocation test**

Approve and assume a VAE grant, deny it, then assert a lock targets that access-request ID, the old identity is rejected, and a new app session cannot be created.

- [ ] **Step 2: Write a live-connection expiry/lock regression test**

Open an HTTP/WebSocket-like app connection through the real connection monitor; assert it closes when the grant certificate expires and when the access-request lock arrives before expiry.

- [ ] **Step 3: Run focused tests and verify failure**

Run: `go test ./lib/auth ./lib/srv/app -run 'VAEApp.*(Revok|Disconnect|Expire)' -count=1`

Expected: FAIL because VAE denial does not yet create a lock.

- [ ] **Step 4: Create the lock before persisting denial**

Follow the rent-a-root path in `SetAccessRequestState`; target the access-request ID, use a non-sensitive message, and retain the lock until the maximum possible certificate expiry so delayed clients cannot reconnect.

- [ ] **Step 5: Run focused tests**

Run: `go test ./lib/auth ./lib/srv/app -run 'RentARoot|VAEApp' -count=1`

Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add lib/auth/auth_with_roles.go lib/auth/auth_with_roles_test.go lib/srv/app/server_test.go
git commit -m "feat: terminate revoked VAE app sessions"
```

### Task 5: Add the narrow Web API

**Files:**
- Create: `lib/web/vae_access.go`
- Create: `lib/web/vae_access_test.go`
- Modify: `lib/web/apiserver.go`
- Modify: `lib/web/ui/usercontext.go`
- Modify: `lib/web/ui/usercontext_test.go`

**Interfaces:**
- Produces: `CanManageVAEAccess(services.RoleSet) bool` for exact `pm` or `super-admin` roles and `CanActivateVAEAccess(services.RoleSet) bool` for exact base `vae` users.
- Produces endpoints:
  - `GET /webapi/sites/:site/vae-access/catalog`
  - `GET /webapi/sites/:site/vae-access/grants`
  - `POST /webapi/sites/:site/vae-access/grants`
  - `POST /webapi/sites/:site/vae-access/grants/:id/revoke`
  - `GET /webapi/sites/:site/vae-access/mine`
- Grant input: `{username: string, applicationName: string, ttlMinutes: number, reason: string}`.
- Response DTOs expose only request ID/state/expiry, VAE username, app name/display label, and reason.

- [ ] **Step 1: Write strict request-decoding tests**

Assert JSON content type, body-size limit, unknown-field rejection, trimmed required reason, integer TTL, and rejection of browser-provided role/label/cluster/expiry fields.

- [ ] **Step 2: Write authorization and catalog tests**

Assert PM and super-admin access; deny VAE/unrelated roles. Catalog includes only users whose static roles are exactly `[vae]` and local apps with `env: plant` plus non-empty `vs-id`; DTOs omit URI, roles, annotations, and secrets.

- [ ] **Step 3: Write grant/revoke integration tests**

Assert server resource lookup, grant duration independent of PM-session expiry, admin-action MFA, one-active conflict, target mismatch denial, audit-backed exact request creation, lock-before-delete revocation, and `DeleteUserAppSessions` invocation only after successful authorization.

- [ ] **Step 4: Run Web tests and verify failure**

Run: `go test ./lib/web -run 'VAEAccess' -count=1`

Expected: FAIL because handlers and routes do not exist.

- [ ] **Step 5: Implement manager and VAE capability helpers**

Return opaque booleans in user context; never serialize internal temporary-role or annotation names to the browser.

- [ ] **Step 6: Implement catalog/list/mine handlers**

Gate the handler before using the proxy's privileged client. Re-fetch and filter every user/app server-side; deduplicate app replicas by exact app name; support only the local cluster.

- [ ] **Step 7: Implement grant and revoke handlers**

Construct the exact Access Request server-side. On revoke, set denied state so Auth creates the lock, then delete application sessions whose certificate contains that exact request ID. After successful durable lock and denial, cleanup failure does not undo revocation: log it and return success, with Auth retrying from durable locks on startup and every 30 seconds. Immediate cleanup and background retries use the same request-ID matching helper and preserve replacement-grant sessions.

- [ ] **Step 8: Register routes and run tests**

Run: `go test ./lib/web -run 'VAEAccess|UserContext' -count=1`

Expected: PASS.

- [ ] **Step 9: Commit**

```bash
git add lib/web/vae_access.go lib/web/vae_access_test.go lib/web/apiserver.go lib/web/ui
git commit -m "feat: add guarded VAE access API"
```

### Task 6: Add PM management and VAE activation UI

**Files:**
- Modify: `web/packages/teleport/src/config.ts`
- Create: `web/packages/teleport/src/services/vaeAccess/types.ts`
- Create: `web/packages/teleport/src/services/vaeAccess/vaeAccess.ts`
- Create: `web/packages/teleport/src/services/vaeAccess/vaeAccess.test.ts`
- Create: `web/packages/teleport/src/VaeAccess/VaeAccess.tsx`
- Create: `web/packages/teleport/src/VaeAccess/VaeAccess.test.tsx`
- Create: `web/packages/teleport/src/VaeAccess/ActivateVaeAccess.tsx`
- Create: `web/packages/teleport/src/VaeAccess/ActivateVaeAccess.test.tsx`
- Modify: `web/packages/teleport/src/features.tsx`
- Modify: `web/packages/teleport/src/features.test.ts`
- Modify: `web/packages/teleport/src/teleportContext.tsx`
- Modify: `web/packages/teleport/src/types.ts`

**Interfaces:**
- Consumes: Task 5 endpoints and opaque `canManageVAEAccess`/`canActivateVAEAccess` user-context flags.
- Produces: `/web/vae-access` PM page and a VAE activation action on the shared Resources page. It calls existing `websession.renewSession({requestId})`, reloads user context, clears kind/search/query/status/pinned-only filters, and displays All Resources. The fallback activation route also opens an unfiltered Resources view.

- [ ] **Step 1: Write service-client failing tests**

Assert exact methods/URLs for catalog, grants, create, revoke, and mine. Verify the create body contains only username, application name, TTL minutes, and reason.

- [ ] **Step 2: Write PM-page failing tests**

Assert capability-gated navigation, catalog selectors, 30-minute default, 5-minute/3-hour validation, required reason, disabled double-submit, conflict/error rendering, current grant display, and revoke confirmation.

- [ ] **Step 3: Write VAE activation failing tests**

Assert no grant shows no resources/action; approved grant shows only “Activate remote desktop”; activation renews with that exact request ID; mismatched renewal response fails closed; an already active request refreshes Resources without renewing again. Test activation from Servers-only, Applications with excluding filters, advanced search, and an already unfiltered view.

- [ ] **Step 4: Run focused frontend tests and verify failure**

Run from `web`: `yarn test packages/teleport/src/services/vaeAccess packages/teleport/src/VaeAccess --runInBand`

Expected: FAIL because the service and components do not exist.

- [ ] **Step 5: Implement the typed service and configuration paths**

Use the existing `api` and `generatePath` patterns from `services/rentARoot`; do not introduce a dependency or generic access-request DTO.

- [ ] **Step 6: Implement the PM page with existing design components**

Show eligible server-returned options only. After a successful mutation, update the grant list immediately using the server-confirmed result; polling reconciles later changes and other managers' actions. Never infer authorization from hidden controls. This is polling plus local state updates, not WebSocket push.

- [ ] **Step 7: Implement VAE activation**

Use the existing web-session renewal mechanism. Do not place the request ID in local storage or URL query parameters.

- [ ] **Step 8: Register capability-gated features and run tests**

Run from `web`: `yarn test packages/teleport/src/features.test.ts packages/teleport/src/VaeAccess packages/teleport/src/services/vaeAccess --runInBand`

Expected: PASS.

- [ ] **Step 9: Commit**

```bash
git add web/packages/teleport/src
git commit -m "feat: add VAE access management UI"
```

### Task 7: Prove isolation end to end and document operations

**Files:**
- Modify: `lib/web/vae_access_test.go`
- Modify: `lib/srv/app/server_test.go`
- Create: `docs/pages/enroll-resources/application-access/vae-access.mdx`
- Modify: `deploy/server/README.md`

**Interfaces:**
- Consumes: all earlier tasks.
- Produces: deployment and incident-response instructions plus final security regression suite.

- [ ] **Step 1: Add the end-to-end authorization matrix test**

For one VAE, App A, App B, and a node, assert: before activation no resources; after activating App A only App A lists/connects; App B list/direct URL is denied; node list/SSH authorization is denied; a second grant conflicts; revocation closes App A and prevents reconnect; expiry does the same.

- [ ] **Step 2: Add PM negative tests**

Assert PM cannot mutate users/roles, create arbitrary access requests, manage locks directly, delete arbitrary users' sessions, grant non-plant apps, grant non-VAE users, grant themselves, or bypass MFA through the VAE endpoints.

- [ ] **Step 3: Run security-focused Go tests**

Run: `go test ./deploy/server/roles ./lib/services/local ./lib/auth ./lib/web ./lib/srv/app -run 'VAEApp|VAEAccess|RentARoot' -count=1`

Expected: PASS.

- [ ] **Step 4: Run frontend tests and type checks**

Run from `web`: `yarn test packages/teleport/src/features.test.ts packages/teleport/src/VaeAccess packages/teleport/src/services/vaeAccess --runInBand`

Run from `web`: `yarn type-check`

Expected: PASS.

- [ ] **Step 5: Run broader affected-package tests**

Run: `go test ./lib/services/... ./lib/auth/... ./lib/web/... ./lib/srv/app/... -count=1`

Expected: PASS.

- [ ] **Step 6: Document deployment and emergency revocation**

Document applying the three roles, assigning only `vae` or `pm`, MFA requirement, TTL bounds, one-grant behavior, audit events, direct-URL denial, `disconnect_expired_cert`, application-session deletion, lock-watcher monitoring, loopback-only noVNC prerequisite, and the inherent privacy risk of sharing the active physical desktop.

- [ ] **Step 7: Preserve unrelated deployment changes**

Do not modify unrelated VS-side files. Per user clarification, pre-existing `deploy/vs` differences are excluded from this feature's acceptance gate.

- [ ] **Step 8: Commit**

```bash
git add lib/web/vae_access_test.go lib/srv/app/server_test.go docs/pages/enroll-resources/application-access/vae-access.mdx deploy/server/README.md
git commit -m "test: verify VAE app access isolation"
```

## Final acceptance gate

- [ ] PM and super-admin can grant one eligible local noVNC app to an exact VAE user with a 5m–3h TTL and mandatory reason.
- [ ] VAE cannot self-grant, cannot receive a grant with another permanent role, and cannot hold two grants.
- [ ] Before activation, VAE sees no resources; after activation, only the granted app is visible and usable.
- [ ] App B direct URL and all node/SSH operations fail at the backend.
- [ ] Natural expiry and early revoke both close an active noVNC connection and prevent reconnect.
- [ ] PM has no generic mutation permissions; mutation endpoints require MFA and validate resources server-side.
- [ ] Existing rent-a-root behavior and tests remain unchanged.

## Review follow-ups (2026-12-03)

- [ ] Implement VAE access history in the reserved bottom row of the manager page (requested 2026-12-04). The page now stacks the grant form, active grants, and a history placeholder vertically. History data retrieval and display remain future work; the placeholder does not imply that historical records are currently available.

- [x] Clear excluding Resources filters on activation and add regression tests, including Servers-only activation. Four Resources filter cases pass; the fallback route explicitly disables pinned-only preferences.
- [x] Reject wildcard cluster/app IDs in the private claim helper, matching Auth validation; negative tests pass.
- [x] Update TTL comments/spec/operator documentation: fixed creation-time deadline, unaffected by sessions, logout, or VS downtime.
- [ ] Preserve the original Teleport login through temporary grant expiry and revocation for both VAE and Rent-a-Root (expanded 2026-12-04). Activation currently caps the browser session at the grant deadline. Preserve the original login deadline server-side and provide narrowly authenticated recovery to current permanent roles only, without extending that deadline or restoring temporary permissions. Recover before frontend logout and during full-page reload/user-context bootstrap; do not rely solely on polling or a timer in a foreground tab. VAE should return to empty Resources; root requesters should return to ordinary permissions. Reject recovery after original login expiry and continue enforcing user/account/role locks. Keep temporary credential expiry, request locks, active-connection termination, and reconnect denial intact. The existing revoke failure is reproduced by `TestVAEAccessEndToEnd/revoke`: `/sessions/web/renew` with `switchback:true` returns 403 because its caller identity carries the locked request; the old test hid this by signing in again. Add coverage for natural expiry, early revocation, sleeping tabs, reload, original login expiry, unrelated locks, and cross-user recovery attempts in both workflows. This is a security-sensitive recovery change, not a TTL increase; design and implementation remain pending.
- [x] Fix the revoke/regrant concurrency window: immediate cleanup and background retries now share `services.DeleteAppSessionsForAccessRequests`, matching certificate `ActiveRequests` instead of deleting by username. Lock-before-denial-before-cleanup ordering is unchanged. The Web regression interleaves G2 creation/activation after G1 denial and before cleanup; it failed against the old code because G2's session was deleted, then passed three consecutive runs with the fix. It verifies G1's identity stays denied, G2's identity stays authorized, replacement sessions survive retries, MFA is required, and cleanup failure retains the lock. The existing Auth restart/pagination cleanup regression also passes.
- [ ] Improve root-request reviewer responsiveness with server-confirmed local updates after successful approve/deny, followed by authoritative refetch and existing three-second polling. Feasible in `RentARoot/Requests.tsx`; current service mutations return `Promise<void>`, so do not invent server-derived expiry or other fields. Either update only the confirmed state locally or consume an authoritative response if available. Preserve stale-response protection and non-overlapping fetches. Test immediate acting-PM feedback, mutation failure without a false success state, an older poll finishing after the action, and other PMs converging on the next poll. No WebSocket dependency.
- [x] Cleanup-fix verification: complete `lib/services`, `lib/auth`, and `lib/web` package suites passed with `go test -p 2 ... -count=1 -timeout=5m`; cleanup regression passed three consecutive runs; `git diff --check` passed. Logs: `/tmp/vae-cleanup-packages.log`, `/tmp/vae-cleanup-repeat.log`. The separate switchback/403 blocker is unchanged.
- [x] Complete the broad Go regression suite: `go test -p 2 ./lib/services/... ./lib/auth/... ./lib/web/... ./lib/srv/app/... -count=1 -timeout=5m`. Completed with exit 0 on 2026-12-03; log: `/tmp/vae-full-regression.log`. This package suite excludes `integration/appaccess`; its passing result does not clear the recovery blocker above.
- [x] Re-run focused frontend tests (7 suites, 74 tests), type checking, focused claim/role Go tests, and `git diff --check`: passed on 2026-12-03.
- [ ] Pass the strengthened server-side WebSocket E2E test. Run completed but FAILS on revoked-session switchback (HTTP 403), not on resource isolation or active-connection shutdown. Regression retained in `integration/appaccess/vae_access_test.go`; log: `/tmp/vae-recovery-check.log`.
