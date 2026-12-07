# Rent-a-Root SSH Access Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let an eligible user request root SSH access to one selected node, let only a super admin approve or deny it, expire unanswered requests after one hour, and grant approved root access for exactly one hour from approval without requiring logout.

**Architecture:** Reuse Teleport's existing Access Request storage, authorization, audit events, web-session renewal, certificate traits, and certificate-expiry disconnect behavior. Add one tightly validated Community-only workflow called `rent-a-root`; its API never accepts a role name or duration from the browser, and its UI never exposes the internal role name. Keep the existing `ssh-access` role additive for normal logins while `rent-a-root` contributes only `root` for the approved node.

**Tech Stack:** Teleport v18 Go Auth/Proxy services, Teleport role v7 YAML, React/TypeScript Web UI, Jest/Testing Library, Go tests.

**Spec:** This plan captures the requirements agreed in the conversation: node-specific root SSH requests, super-admin-only review under **Zero Trust Access → Requests**, one-hour pending expiry, one hour of access measured from approval, no logout, hidden internal role name, and root SCP/SFTP support.

## Edition and License Boundary

- Build and test this only as the source-built open-source variant (`modules.BuildOSS`) from the public source tree. Do not import from `e/`, copy Enterprise UI/backend code or assets, require an Enterprise license, or call an Enterprise-only service.
- This fork compiles Teleport from source, so the repository's AGPL-3.0 terms apply to the non-`api/` source. Preserve copyright/license notices and provide remote users a prominent way to obtain the complete corresponding source for the deployed modified version, including build/install scripts.
- Do not describe this fork or feature as an official Teleport product, and do not remove Teleport legal notices or imply Teleport endorsement.
- Treat the downloaded Community binary license separately from this source build. The repository's `build.assets/LICENSE-community` currently limits those distributed binaries to organizations with fewer than 100 employees and under USD 10 million annual revenue; do not assume that binary license governs a source-built fork.
- Before production deployment, have counsel confirm the organization's AGPL source-offer process, distribution model, branding, patent/trademark position, and any customer contract implications. Engineering tests can prove the Community build boundary, but cannot guarantee legal compliance.

## Global Constraints

- Keep `rent-a-root` internal. User-facing API responses and UI copy say “Root SSH access” and never render the role name.
- Scope every request to exactly one existing SSH node by immutable resource ID. Never grant root across every node matched by the role.
- The browser may submit only `nodeId` and `reason`; the server supplies user, role, resource kind, duration, annotations, and state.
- Return a workflow-specific DTO from every endpoint. Never serialize the underlying Access Request roles or system annotations to this UI.
- Only a user who already has normal SSH access to the selected node may request root there. Re-check this on the server; hiding a button is not authorization.
- A requester cannot approve or deny their own request. Review requires both `access_request:update` and Teleport's existing admin-action MFA authorization.
- Pending requests expire one hour after creation. Approval atomically resets access expiry to one hour after approval; denial never changes expiry.
- Reject only a pending or approved **unexpired** duplicate for the same user and node. Once the earlier request is denied or its access expiry passes, the user may create a fresh request with a new reason and approval cycle, unless that request is still the current activated browser session; switch back or wait for expiry first.
- Approval does not mutate the user's stored roles. It produces an assumed-role session/certificate, preserving normal `ssh-access` logins.
- Existing role deny rules override allows. Remove `deny.logins: [root]` only from roles eligible for this workflow, then prove root is still absent without an approved request.
- `rent-a-root.options.ssh_file_copy` is `true`. Keep `ssh_file_copy: true` on every eligible base role because Teleport combines role options conservatively.
- The tracked `cloud-read-access`, `cloud-admin-full-access`, and `ssh-access` roles currently set `ssh_file_copy: true`; verify the live roles match before rollout. If any effective role is false, SCP/SFTP remains disabled even when `rent-a-root` is true.
- If policy requires file transfer to remain false for ordinary `cloud-read-access` but become true only during root access, stop before implementation: the additive assumed-role session cannot express that because false wins. Choose either the current policy (file transfer already allowed normally) or a separately designed elevated session that does not stack the denying role.
- Set `disconnect_expired_cert: true` and cap the elevated certificate/session at one hour so an open root SSH/SCP/SFTP connection is terminated at expiry.
- Denial creates an expiring lock for the approved access-request ID so active root SSH/SCP/SFTP connections are terminated without affecting the browser session, ordinary SSH sessions, or later requests.
- Do not remove Teleport's general Enterprise gate for Resource Access Requests. Permit only the exact server-marked `rent-a-root` shape in Community builds; all other resource requests must continue to return `ErrRequiresEnterprise`.
- Reject `root`, selected deployment service accounts, and malformed or unsafe `vs-user` values in the SSH access watcher before they can enter `ssh-access`. This is not a complete Linux service-account detector; dynamically named service accounts remain an operator-review risk.
- Preserve the access-request create event and the dedicated approve/deny endpoint's access-request update event; session renewal emits no separate use event, while subsequent SSH events carry the active request ID. Avoid logging request MFA responses or credentials.

## Role Composition and Session Behavior

| State | Effective SSH logins | Node scope | Session action |
|---|---|---|---|
| Normal | Existing `ssh-access` and base-role logins; never `root` | Existing base-role node labels | No change |
| Pending/denied/expired | Same as normal | Same as normal | No change |
| Approved but not activated | Same as normal | Same as normal | User clicks **Activate root access** |
| Activated | Normal logins plus `root` from `rent-a-root` | Root only on the requested node; ordinary roles retain their existing resource scope | Renew current web session; start a new SSH connection as `root` |
| One hour after approval | Normal roles only after switchback/renewal | Base scope | Elevated SSH/SCP/SFTP connection is disconnected at certificate expiry |

There is no conflict with `ssh-access`: role allows are additive, the shortest applicable TTL wins, and a server-derived node ID trait narrows only the internal root role. The one real conflict is an explicit `deny.login: root`; Teleport deny rules win over every allow and therefore must be removed only from eligible base roles.

## Review Focus

- A forged generic resource request, altered role, multiple node IDs, non-node kind, mismatched annotation, or duration over one hour must still fail in Community Edition.
- Concurrent approvals must not extend access repeatedly. The successful pending-to-approved compare-and-swap fixes both approval time and expiry once.
- Expired pending requests must be absent from the review queue and impossible to approve even if a stale browser posts their ID.
- A super admin can list and review; a normal user can read only their own workflow status and cannot enumerate other users' requests.
- Root is never added to `ssh-access`, user traits, stored user roles, or a node's `vs-user` label.
- The root action must not appear for a node the requester cannot access normally.
- SCP/SFTP must work while activated and stop with the same certificate expiry as SSH.
- The finished binary must report/use the Community build type and pass without an Enterprise license or Enterprise packages.

---

### Task 0: Establish the Community and license compliance gate

**Files:**
- Modify: `deploy/server/Dockerfile`
- Modify: `deploy/server/README.md`
- Modify: the existing Web UI legal-notice/source-link component found during implementation
- Create: `deploy/server/verify-community-build.sh`

**Interfaces:**
- The deployed UI exposes a prominent link to the exact corresponding source revision and build instructions.
- A deployment check fails if the binary is Enterprise, requires a license, contains an `e/` dependency in this feature, or cannot identify its source revision.

- [ ] **Step 1: Record the licensing decision before implementation**

Confirm whether the deployment is source-built under AGPL-3.0 or uses Teleport-distributed Community binaries under `build.assets/LICENSE-community`. For this plan, record the expected answer as source-built AGPL-3.0 and obtain legal approval for the source-offer and branding approach.

- [ ] **Step 2: Add a failing Community-build verification**

Create a small shell check that inspects the built `teleport` binary/version/build metadata, starts it without an Enterprise license, verifies the source revision/link is configured, and rejects imports or generated bundles from `e/` for the new workflow.

- [ ] **Step 3: Make the deployment satisfy the check**

Embed the git revision, preserve legal notices, and add a visible source link pointing to the complete corresponding source and build/install material for that exact deployed revision. Do not change product branding beyond what counsel approves.

- [ ] **Step 4: Verify and archive legal sign-off**

Run `deploy/server/verify-community-build.sh` against the release image. Record counsel's approval outside the repository if it contains privileged advice; keep only the non-confidential compliance checklist/result in deployment documentation.

- [ ] **Step 5: Commit the edition boundary**

Commit: `build(community): verify source and license boundary`

### Task 1: Harden role configuration before removing the root deny

**Files:**
- Create: `deploy/server/roles/rent-a-root.yaml`
- Modify: `deploy/server/roles/cloud-read-access.yaml`
- Modify: `deploy/server/roles/cloud-admin-full-access.yaml`
- Modify: `deploy/server/roles/super-admin.yaml`
- Modify: `deploy/server/apply-roles.sh`
- Modify: `deploy/server/automation/ssh-access-watcher/main.go`
- Create: `deploy/server/automation/ssh-access-watcher/main_test.go`

**Interfaces:**
- `rent-a-root` grants login `root`, wildcard node labels, `max_session_ttl: 1h`, `disconnect_expired_cert: true`, `ssh_file_copy: true`, and existing command/network recording. The documented eligible-role combination leaves agent forwarding disabled; because Teleport OR-combines the option, operators must verify no additional active role enables it.
- Eligible base roles declare `allow.request.search_as_roles: [rent-a-root]`, a required reason, `max_duration: 1h`, and the server-recognized workflow annotation.
- `super-admin` gains `access_request` list/read/update permissions for the review UI; it retains permanent root for administrators.

- [ ] **Step 1: Write watcher security tests first**

Extract a small pure `isAllowedVSLogin(string) bool` check and add table tests rejecting empty values, `root`, reserved system accounts used by the deployment, whitespace/control characters, and invalid Unix login syntax while accepting current customer usernames.

The watcher currently turns the node-provided `vs-user` label into a login in the shared `ssh-access` role. This validation prevents a compromised or misconfigured node from publishing `vs-user: root` (or a selected deployment service account) and converting temporary root into standing access. It does not identify every Linux service account: dynamically named accounts remain an operator-review risk. It does not add root, change valid customer logins, or participate in request approval.

- [ ] **Step 2: Run the focused watcher test and verify failure**

Run `go test ./deploy/server/automation/ssh-access-watcher -run TestIsAllowedVSLogin -count=1`; expect failure because the validator does not exist.

- [ ] **Step 3: Enforce the validation at the trust boundary**

Call the validator immediately after reading `vs-user` and before fetching or updating `ssh-access`. Log the node and rejection reason without copying untrusted control characters into structured fields.

- [ ] **Step 4: Add the minimum role configuration**

Create `rent-a-root`, add the request stanza and trusted annotation to only the intended requester roles, add review verbs to `super-admin`, and apply the new role from `apply-roles.sh`. Keep `ssh_file_copy: true` on `cloud-read-access`, `cloud-admin-full-access`, `ssh-access`, and `rent-a-root`.

Before changing any live role, compare `tctl get role/<name>` with the tracked YAML. If a live eligible role has `ssh_file_copy: false`, pause for the file-transfer policy decision above rather than silently broadening normal-user file access.

- [ ] **Step 5: Remove the conflicting root deny last**

Remove `deny.logins: [root]` from eligible requester roles only after the watcher guard and request configuration are present. Do not add `root` to any ordinary allow list.

- [ ] **Step 6: Verify role parsing and watcher behavior**

Run the watcher test plus the repository's existing role validation/apply dry-run command. Inspect all assigned eligible roles for any remaining root deny and verify `rg -n "root" deploy/server/roles/ssh-access.yaml` returns no login entry.

- [ ] **Step 7: Commit the security foundation**

Commit: `feat(access): define guarded rent-a-root roles`

### Task 2: Make request expiry approval-relative and concurrency-safe

**Files:**
- Modify: `constants.go`
- Modify: `lib/services/local/dynamic_access.go`
- Modify: `lib/services/local/dynamic_access_test.go`
- Modify: `lib/services/expiry/expiry_test.go`

**Interfaces:**
- Shared constants define the internal role, workflow annotation key/value, and one-hour pending/access duration.
- The local Dynamic Access service owns the atomic pending-to-approved expiry transition.

- [ ] **Step 1: Add clock-controlled failing tests**

Cover: creation expiry at `created+1h`; approval at `created+40m` changes both access and resource expiry to `approved+1h`; denial does not extend expiry; approving after pending expiry fails; a second/concurrent approval cannot move the original approval time or extend access.

- [ ] **Step 2: Run focused tests and verify the approval-relative assertions fail**

Run `go test ./lib/services/local -run 'Test.*RentARoot' -count=1` and the matching expiry-service test.

- [ ] **Step 3: Implement the transition inside the existing compare-and-swap loop**

Recognize only requests carrying the validator-derived system annotation and exact internal role. On the first pending-to-approved transition, use the backend clock to set assume start time, access expiry, and metadata expiry to `now` and `now+1h` in the same conditional update. Reject resolution after metadata expiry and reject any later approval that would extend access.

- [ ] **Step 4: Verify generic Access Request semantics remain unchanged**

Run `go test ./lib/services/local ./lib/services/expiry -count=1`; confirm ordinary approvals retain current behavior and expired resources are cleaned by the existing expiry service.

- [ ] **Step 5: Commit the timer invariant**

Commit: `feat(access): anchor rent-a-root expiry to approval`

### Task 3: Permit only the trusted node-scoped workflow in Community certificates

**Files:**
- Modify: `lib/auth/auth.go`
- Modify: `lib/auth/access_request_test.go`
- Modify: `lib/auth/tls_test.go`

**Interfaces:**
- The existing Community Resource Access Request gate remains the default.
- A private validator accepts a Community exception only when the active approved request, certificate roles, system annotation, expiry, and server-derived one-node trait all agree.

- [ ] **Step 1: Add negative-first certificate tests**

Prove Community cert generation rejects the existing generic resource request cases plus forged variants: missing/wrong annotation, wrong role, extra role, two resources, non-node resource, request/certificate resource mismatch, pending/denied/expired request, and multiple active requests.

- [ ] **Step 2: Add one positive workflow test**

Create a server-marked, approved `rent-a-root` request for one node and assert the resulting SSH certificate contains `root`, the exact server-derived node trait, no global resource restriction, and an expiry no later than approval plus one hour.

- [ ] **Step 3: Run tests and verify only the positive case fails at `ErrRequiresEnterprise`**

Run `go test ./lib/auth -run 'Test.*RentARoot|Test.*ResourceAccess.*Community' -count=1`.

- [ ] **Step 4: Replace the broad edition check with a narrow helper**

In Community builds, call the helper before returning `ErrRequiresEnterprise`. The helper must load/compare the active request server-side and fail closed on every mismatch. Do not key the exception on a client-supplied role string alone.

- [ ] **Step 5: Run the relevant auth suite**

Run `go test ./lib/auth -run 'Test.*AccessRequest|Test.*RentARoot|Test.*TLS' -count=1` and confirm non-workflow resource requests are still Enterprise-only.

- [ ] **Step 6: Commit the narrow edition exception**

Commit: `feat(auth): allow scoped rent-a-root certificates in community`

### Task 4: Add a server-controlled Community Web API

**Files:**
- Create: `lib/web/rent_a_root.go`
- Create: `lib/web/rent_a_root_test.go`
- Modify: `lib/web/apiserver.go`
- Modify: `lib/web/ui/usercontext.go`
- Modify: `lib/web/ui/usercontext_test.go`

**Interfaces:**
- `POST /webapi/sites/:site/rent-a-root/requests` with `{nodeId, reason}` creates a pending request for the current user.
- `GET /webapi/sites/:site/rent-a-root/requests/mine` returns only the current user's current/recent workflow state needed by the UI.
- `GET /webapi/sites/:site/rent-a-root/requests` returns unexpired pending requests and is authorized by `access_request:list/read`.
- `POST /webapi/sites/:site/rent-a-root/requests/:id/approve` and `/deny` call the existing state update path; approval requires the existing `Teleport-MFA-Response` admin-action mechanism.
- User context adds only `canRequestRootAccess: boolean`; it does not expose `rent-a-root` to the UI.

- [ ] **Step 1: Write API authorization and validation tests**

Cover normal creation, missing reason, unknown/inaccessible node, extra JSON fields, duplicate active request for the same user/node, cross-user listing, self-approval, non-admin review, missing MFA, stale expired approval, and successful super-admin approve/deny.

Add a lifecycle case proving a denied or expired prior request does not block a fresh request, while a pending or approved unexpired request for the same user/node does.

- [ ] **Step 2: Run the focused web tests and verify route failures**

Run `go test ./lib/web -run 'TestRentARoot|TestUserContext.*RootAccess' -count=1`.

- [ ] **Step 3: Implement creation with existing Access Request services**

Resolve the selected node, re-check normal access using the current user's base-role access checker, create exactly one `node` resource ID via `services.NewAccessRequestWithResources`, and overwrite all server-owned fields. Run the existing Access Request validator so it derives the trusted system annotation from role configuration, assert the derived marker, and set pending metadata expiry to the server clock plus one hour. Do not accept a system annotation from the request body.

- [ ] **Step 4: Implement least-privilege read and review handlers**

Filter mine by authenticated username and workflow marker. Filter admin listing to unexpired pending workflow requests. Map both results to an explicit DTO containing only request ID, user where authorized, node identity/display name, reason, state, creation time, access expiry, and metadata expiry. Delegate state updates to `ServerWithRoles.SetAccessRequestState` so self-review, RBAC, MFA, concurrency, and audit rules remain centralized.

- [ ] **Step 5: Add the opaque capability flag**

Set `canRequestRootAccess` from the authenticated user's server-side role set/request configuration. Do not serialize `AllowedSearchAsRoles` or the internal role for this UI decision.

- [ ] **Step 6: Run focused and regression web tests**

Run `go test ./lib/web ./lib/web/ui -run 'TestRentARoot|TestUserContext|TestRenewWebSession' -count=1`.

- [ ] **Step 7: Commit the API slice**

Commit: `feat(web): expose guarded root access requests`

### Task 5: Add the user request and activation flow to Servers

**Files:**
- Modify: `web/packages/teleport/src/config.ts`
- Modify: `web/packages/teleport/src/services/user/types.ts`
- Modify: `web/packages/teleport/src/services/user/user.ts`
- Create: `web/packages/teleport/src/services/rentARoot/rentARoot.ts`
- Create: `web/packages/teleport/src/services/rentARoot/types.ts`
- Create: `web/packages/teleport/src/RentARoot/RequestRootDialog.tsx`
- Create: `web/packages/teleport/src/RentARoot/RequestRootDialog.test.tsx`
- Modify: `web/packages/teleport/src/UnifiedResources/ResourceActionButton.tsx`
- Modify: `web/packages/teleport/src/UnifiedResources/ResourceActionButton.test.tsx`

**Interfaces:**
- Eligible users get **Request root access** beside the normal node connect action.
- The dialog shows node name, required reason, one-hour pending expiry, and that approved access lasts one hour from approval.
- Approved requests show **Activate root access**, which calls the existing `websession.renewSession({requestId})`, refreshes user context, and offers a new `root` SSH connection.

- [ ] **Step 1: Add failing component tests**

Prove the action is hidden when `canRequestRootAccess` is false, is node-specific when shown, requires a reason, sends no role/duration, renders pending/denied/expired states without the internal role name, and activates an approved request through session renewal.

- [ ] **Step 2: Run the focused Jest tests and verify failure**

Run `pnpm test web/packages/teleport/src/RentARoot/RequestRootDialog.test.tsx web/packages/teleport/src/UnifiedResources/ResourceActionButton.test.tsx --runInBand`.

- [ ] **Step 3: Add the smallest typed service and dialog**

Use existing HTTP, dialog, alert, and button components. Keep status polling limited to an open dialog/page or use the existing query refresh pattern; do not add a global notification system.

- [ ] **Step 4: Reuse web-session renewal instead of logout/login**

On activation, call `renewSession({requestId})`. The backend loads the approved request, appends `rent-a-root` to the new web session's roles, derives the exact node ID trait, caps the session at the request expiry, and records `ConsumedAccessRequestID`. The internal role uses that trait to grant root only on the approved node without globally filtering the user's normal resources. Replace the browser session cookie with that renewed session, reload user context/resource logins, and open/offer a new SSH tab with login `root`. Existing normal SSH connections do not gain privileges and no full logout is needed.

- [ ] **Step 5: Add voluntary switchback and expiry handling**

Show **End root access** while the current user context contains the consumed request ID and call `renewSession({switchback: true})` when clicked. At the exact approved expiry, let the backend-expiring web session and SSH certificate remain authoritative; do not switch back early and silently shorten the promised hour. After expiry the user may need to authenticate a normal web session again before submitting the next request. No logout is required to activate approved root access.

- [ ] **Step 6: Verify UI types and behavior**

Run the focused Jest tests and `pnpm type-check`. Assert rendered text contains neither `rent-a-root` nor raw role data.

- [ ] **Step 7: Commit the requester UI**

Commit: `feat(ui): request and activate temporary root ssh access`

### Task 6: Add super-admin Requests under Zero Trust Access

**Files:**
- Create: `web/packages/teleport/src/RentARoot/Requests.tsx`
- Create: `web/packages/teleport/src/RentARoot/Requests.test.tsx`
- Modify: `web/packages/teleport/src/features.tsx`
- Modify: `web/packages/teleport/src/types.ts`
- Modify: `web/packages/teleport/src/Navigation/navTitles.ts` (or the existing `NavTitle` definition file found during implementation)
- Modify: `web/packages/teleport/src/config.ts`
- Modify: `web/packages/teleport/src/teleportContext.tsx`
- Modify: `web/packages/teleport/src/mocks/contexts.ts`

**Interfaces:**
- A **Requests** item appears in `NavigationCategory.ZeroTrustAccess` only when `userAcl.accessRequests.list/read/update` permits review.
- The page shows pending user, node, reason, requested time, and “expires in”; approve/deny actions use the existing WebAuthn/MFA ceremony and API header path.

- [ ] **Step 1: Add failing navigation and review tests**

Cover super-admin visibility, normal-user absence, pending-only rows, disappearance at pending expiry, approval/denial confirmation, required MFA, API errors, and no internal role name in rows or dialogs.

- [ ] **Step 2: Run the focused Jest tests and verify failure**

Run `pnpm test web/packages/teleport/src/RentARoot/Requests.test.tsx web/packages/teleport/src/features.test.tsx --runInBand` using the nearest existing feature test if the latter path differs.

- [ ] **Step 3: Register the Community feature and route**

Add a dedicated feature in `ZeroTrustAccess`; do not unlock or fork the existing Enterprise `AccessRequests` feature. Gate navigation and routing on Access Request ACL review permissions, not a client-side role-name comparison.

- [ ] **Step 4: Implement the pending queue**

Render only the narrow API's pending results, refresh after review, and remove rows when their server expiry passes. Expiry in the UI is presentation only; the backend remains authoritative.

- [ ] **Step 5: Reuse the existing MFA request path**

Perform the existing admin-action MFA ceremony and submit `Teleport-MFA-Response` for approve/deny. Never allow the page to bypass or downgrade MFA on retry.

- [ ] **Step 6: Verify access and copy**

Run focused Jest tests and `pnpm type-check`; inspect navigation as a normal user and super admin and assert only the latter sees **Zero Trust Access → Requests**.

- [ ] **Step 7: Commit the reviewer UI**

Commit: `feat(ui): review root access requests`

### Task 7: Document, integrate, and prove the complete security lifecycle

**Files:**
- Modify: `deploy/server/README.md`
- Create: `docs/pages/admin-guides/access-controls/rent-a-root.mdx` (place under the nearest existing Community admin/access-control section during implementation)
- Modify: the corresponding docs navigation file if required
- Add/modify: the smallest existing integration test fixture that provisions the deployment roles

**Interfaces:**
- Operator docs describe eligibility, review, audit, activation, SCP/SFTP, pending/access timers, and recovery if elevated session renewal fails.

- [ ] **Step 1: Add an end-to-end lifecycle test or focused integration harness**

Exercise: eligible user sees one node; submits reason; normal user cannot review; super admin with MFA approves after clock advance; user renews without logout; cert permits `root` only on that node and permits file copy; second node is denied; connection is invalid after approval plus one hour; base login still works.

- [ ] **Step 2: Add expiry and denial scenarios**

Prove an unanswered request cannot be approved after one hour, denied requests cannot be activated, and concurrent review cannot extend the approved deadline.

After the approved hour passes and the user has returned to a base session, submit and approve a new request for the same node. Prove it receives a distinct request ID and a fresh one-hour period measured from the new approval.

- [ ] **Step 3: Document the operator contract**

Explain that `rent-a-root` is internal, `ssh-access` remains the source of normal logins, explicit root denies conflict, activation renews rather than logs out, a new SSH connection is required, and root SCP/SFTP shares the same one-hour certificate. Clarify that ordinary file copy remains allowed by the current `cloud-read-access` base-role policy, that agent-forwarding safety depends on every active role, and the exact audit-event boundaries.

- [ ] **Step 4: Run final focused verification**

Run:

```bash
go test ./deploy/server/automation/ssh-access-watcher ./lib/services/local ./lib/services/expiry ./lib/auth ./lib/web ./lib/web/ui -count=1
pnpm test web/packages/teleport/src/RentARoot web/packages/teleport/src/UnifiedResources/ResourceActionButton.test.tsx --runInBand
pnpm type-check
git diff --check
```

- [ ] **Step 5: Perform a critical security review**

Inspect the focused diff for authorization bypass, self-approval, Enterprise-gate broadening, client-controlled role/duration/state, expiry races, root leakage into ordinary roles, MFA response logging, cross-user request disclosure, and unbounded polling.

- [ ] **Step 6: Commit documentation and lifecycle proof**

Commit: `docs(access): document rent-a-root lifecycle`

## Acceptance Checklist

- [ ] Preserve the original Teleport login after temporary root expiry or denial, restoring only current permanent permissions without extending the original login deadline. Keep elevated SSH/SCP/SFTP disconnection and reconnect denial enforced. Implement and verify alongside the shared VAE/base-session recovery follow-up in [the VAE implementation plan](2026-12-02-vae-application-access.md#review-follow-ups-2026-12-03), including sleeping tabs, reload, expired original logins, and user/account/role locks. Added 2026-12-04; not implemented.

- [ ] The regular user never sees `rent-a-root`, only “Root SSH access.”
- [ ] The request is for one selected SSH node and cannot be widened by editing the request body.
- [ ] Only a super admin sees **Zero Trust Access → Requests** and can review after MFA.
- [ ] The requester cannot review their own request.
- [ ] Pending requests are unusable one hour after creation.
- [ ] Approved access expires exactly one hour after the first successful approval.
- [ ] Activation requires no logout, but a new root SSH connection is required.
- [ ] Existing `ssh-access` logins continue to work and never contain `root`.
- [ ] Root SCP/SFTP works with a valid root certificate during the approved hour; ordinary-session file copy remains governed by the base-role policy.
- [ ] Open elevated connections terminate at certificate expiry.
- [ ] Denial terminates active connections carrying that request ID; ordinary sessions and later requests remain usable.
- [ ] Generic Community resource requests remain Enterprise-gated.
- [ ] The workflow builds and runs with the source-built open-source `modules.BuildOSS` variant, no Enterprise license, and no Enterprise source, assets, dependencies, or entitlements.
- [ ] Remote users can obtain the complete corresponding source for the exact deployed fork revision.
- [ ] A user can create a fresh request after the previous request is denied or fully expired, but cannot stack overlapping requests or bypass an activated matching session before switchback/expiry.
- [ ] Creation emits an access-request create event; approve/deny emit access-request update events; renewal emits no separate use event; later SSH events carry the active request ID.
