# Teleport Server — Setup & Ops

## Source build, AGPL, and production release gate

This deployment builds the public source tree as an OSS (modules.BuildOSS)
build under AGPL-3.0-or-later. It is not a Teleport-distributed Community
binary: build.assets/LICENSE-community governs those distributed Community
binaries (including its under-100-employee and under-US$10-million eligibility
terms) and does not replace the source build's AGPL obligations.

Remote users can use the visible **Source code** link in the AGPL footer to
obtain the exact deployed revision of this fork, including this deployment's
Dockerfile and install scripts. Release automation must supply an immutable
commit SHA to Docker as SOURCE_REVISION. The image records that value in
org.opencontainers.image.revision and marks itself
org.opencontainers.image.teleport.build-type=oss-source; teleport version also
prints the revision as its git reference. Do not deploy a source build without
that build argument and an accessible corresponding-source revision.
`build-and-run.sh` preserves a release-supplied `SOURCE_REVISION`; for a local
one-shot release build it derives the value from the checked-out `HEAD` only
after verifying that tracked, staged, and untracked source changes are absent.
Use `bash deploy/server/build-and-run.sh --check-source-tree` to run that
preflight without building. When invoking Compose directly, export
`SOURCE_REVISION` first and run the source gate from a clean tree.

Before any production deployment, obtain counsel sign-off for the AGPL source
offer process, distribution model, branding/trademark position, patents, and
customer contracts. Engineering checks do not determine legal compliance.

Run the source gate before release, then check the artifact that will be
deployed:

```bash
bash deploy/server/verify-community-build.sh
bash deploy/server/verify-community-build.sh --expected-revision "$(git rev-parse HEAD)" --binary build/teleport
bash deploy/server/verify-community-build.sh --expected-revision "$(git rev-parse HEAD)" --image teleport_deployment:latest
```

Build a release image with the same immutable revision:

~~~bash
bash deploy/server/build-and-run.sh --check-source-tree
docker build --build-arg SOURCE_REVISION="$(git rev-parse HEAD)" -f deploy/server/Dockerfile .
~~~

The image form requires Docker. The check rejects a missing or mismatched
revision, a non-OSS Docker build override, a missing source-offer footer, or
e/ imports in files that implement the rent-a-root workflow. OCI labels make
the image check able to identify this source-build pipeline. A raw binary has
no reliable edition/provenance field in its default version output, so its
check is limited to the expected git revision and explicit Enterprise wording;
it cannot prove that the binary was produced by this Dockerfile. No check
proves legal compliance or inspects enterprise code unrelated to this workflow.

## What this is

One-shot Docker-based deployment of our custom Teleport fork
`switchontech/teleport`, based on stable `v18.10.0`

## Features

- **Rebranded, top to bottom.** Not stock Teleport with a logo swapped in
  — our own theme, our own UI, baked directly into the fork so every
  rebuild ships it automatically. Zero drift, zero manual re-skinning.
- **Every command, every keystroke, on tape.** `enhanced_recording:
  [command, network]` — BPF-based, kernel-level, not shell history, can't
  be disabled or faked from inside the session — captures every command
  and every network connection on every node. Click any session in the
  audit log and watch it back like a video, scrub bar included. Nothing
  anyone did over SSH is ever invisible after the fact.
- **Full remote desktops — recorded too.** VS machines aren't just SSH
  targets, they're one-click remote desktops streamed straight into the
  browser (x11vnc + noVNC, tunneled entirely through Teleport — the VNC
  port itself never touches the network). Desktop sessions get recorded
  and replayed exactly like terminal ones — see the full VNC writeup in
  [`deploy/vs/README.md`](../vs/README.md).
- **4-role RBAC, engineered not improvised.** `super-admin` /
  `cloud-admin-full-access` / `cloud-read-access` / `ssh-access` — every
  operator gets exactly the blast radius they need and not an inch more.
  No per-user hacks, no role sprawl, no "just give them admin for now."
- **Root is off-limits by default.** Exactly one role on the entire
  cluster can touch root (`super-admin`) — every other role is
  hard-denied at the role level (`deny: {logins: [root]}`), enforced by
  Teleport itself, not left to convention, trust, or a README nobody
  reads.
- **New machine joins, access is already waiting.** The
  `ssh-access-watcher` daemon watches the cluster live and grants the
  right login the instant a VS registers — nobody edits a role file to
  onboard hardware, ever.
- **One shared role, real Linux users.** `ssh-access` maps straight onto
  each VS's actual desktop account — the same login the person sitting
  at that machine already has. Access to the VS *is* access as that
  machine's real user, not some synthetic Teleport-only identity.
- **Built from our own source, not a binary download.** This is our
  fork — our patches, our theme — compiled from scratch inside Docker and
  stood up with one command. No Go, Rust, or Node ever touches the host.

## Architecture

- **4-stage Dockerfile**: `builder` (Ubuntu 22.04 + Go 1.25.11 + Rust
  1.94.0 + Node 24.16.0, all installed via direct vendor downloads, not
  Debian's mirrors — those timeout on this network) → `ui-builder`
  (frontend/webassets — targetable in isolation via
  `docker build --target ui-builder`, skipping the Go compile entirely) →
  `binaries` (compiles `teleport`/`tctl`/`tsh` from `/src`, embedding
  `ui-builder`'s webassets) → thin runtime stage with just the 3 binaries
  + entrypoint.
- **`docker-entrypoint.sh`** generates `/etc/teleport.yaml` from env vars
  (`.env`) on every container start, then execs `teleport start`.
- **`docker-compose.yml`**: single service `teleport` (container name
  `teleport_deployment`), `restart: unless-stopped` for crash/reboot
  recovery, named volume `teleport_data` for `/var/lib/teleport`
  (certs/CA/state — survives rebuilds).
- BuildKit cache mounts (`--mount=type=cache`) keep the Go module/build
  cache across rebuilds — first build ~15-20 min, later code-only changes
  much faster.

## Prerequisites (host)

- Docker + docker compose plugin, user in the `docker` group.
- **Do NOT run `setup.sh` with `sudo`** — sudo resets `$(id -u)` inside the
  build, which breaks an internal `useradd` step.
- No Go/Rust/Node needed on host — all toolchains live inside the build
  container.
- The `ssh-access-watcher` step additionally needs `go` on the host to
  compile a small daemon — `install.sh` auto-installs Go 1.25.11 from
  go.dev if it's not already present.

## One-shot setup

```bash
cd teleport/
bash setup.sh
```

First run: no `.env` exists yet → copies `.env.example` → `.env`, exits,
tells you to edit it. Edit `.env` (reference below), re-run.

`setup.sh` (→ `deploy/server/build-and-run.sh`) runs these steps in order:

1. Check `.env` exists
2. `docker compose up -d --build` — build + start, poll `/webapi/ping`
   until healthy (up to 15 min)
3. `apply-roles.sh` — pushes all `roles/*.yaml` to the cluster
4. `create-admin.sh` — creates `$ADMIN_USER` (roles `super-admin,ssh-access`)
   if not already present, prints a signup URL
5. `bake.sh` — bakes the live `PROXY`/`TOKEN`/`CA_PIN` into
   `../vs/setup.sh`, **and** refreshes the `ssh-access-watcher` machine
   identity (see Automation below)
6. `automation/ssh-access-watcher/install.sh` (sudo) — builds + installs
   the watcher as a systemd service

## `.env` reference

| Var | Meaning |
|---|---|
| `PUBLIC_ADDR` | host:port VS machines/browsers reach this server on (e.g. `1.2.3.4.nip.io:3080`) |
| `WEB_PORT` / `AUTH_PORT` / `TUNNEL_PORT` | host-side port mappings (3080/3025/3024) |
| `CLUSTER_NAME` | Teleport cluster name |
| `NODENAME` | this auth/proxy node's name |
| `VS_JOIN_TOKEN` | static join token VS machines use — never expires, keep secret |
| `ADMIN_USER` | first admin user created |
| `LOG_LEVEL` | `DEBUG`/`INFO`/`WARN`/`ERROR` |
| `TELEPORT_EXTRA_ARGS` | extra flags appended to `teleport start` |

## RBAC — the 4 roles (`roles/*.yaml`)

| Role | Scope | Logins | Notes |
|---|---|---|---|
| `super-admin` | root+customer, full cluster admin+audit | static `root`, `customer` | merged built-in editor+auditor rules; `enhanced_recording: [command, network]` |
| `cloud-admin-full-access` | customer only | static `customer` | manage nodes/apps, view audit, no root |
| `cloud-read-access` | customer only | static `customer` | read-only |
| `ssh-access` | supplementary | static literal list — `customer` plus one entry per VS desktop username | attach alongside a primary role; auto-updated by `ssh-access-watcher` when a new VS joins |

Deliberately **no** per-VS custom roles and **no** per-user trait-based
logins — both were tried and rejected as unmaintainable at scale.

## VAE: temporary noVNC application access

The VAE workflow gives a user with only the `vae` role temporary access to one
eligible Linux noVNC application. A `pm` or `super-admin` chooses the exact VAE
user, application, 5-minute to 3-hour TTL, and mandatory reason in **Zero
Trust Access > VAE Access**; grant and revoke require admin-action MFA. The
browser supplies none of the authority-bearing data. The server derives the
root-cluster application, verifies `env: plant` and a non-empty `vs-id`, and
places only its exact resource ID in the short-lived TLS application
certificate. Therefore the VAE user cannot list or open nodes, SSH, or another
application, including through a manually entered URL.

Apply `roles/vae.yaml`, `roles/pm.yaml`, and `roles/vae-app-access.yaml` with
`bash deploy/server/apply-roles.sh`. Assign `vae` only to VAE users and `pm`
only to workflow managers; never assign internal `vae-app-access` statically.
A VAE user may have one pending or approved grant only. On revocation the
server creates an access-request lock before denying the grant and deleting the
user's application sessions; lock watchers disconnect a live noVNC connection.
Natural expiry also disconnects it. Existing access-request and application
session audit events carry the manager, VAE target, application, reason,
expiry, and active request ID without logging certificates, cookies, or VNC
contents.

This is server-only: retain loopback-only noVNC/VNC upstream listeners and do
not change or rerun anything under `deploy/vs/`. For the complete PM workflow,
incident response, security constraints, and safe rollback sequence, see the
[VAE temporary remote desktop access guide](../../docs/pages/enroll-resources/application-access/vae-access.mdx).

## Rent-a-Root: temporary root SSH

Rent-a-Root is a source-build-only, one-node-at-a-time emergency access
workflow. It does not change the normal access model: an eligible user keeps
their ordinary shared `ssh-access` login and can request `root` only for a node
they can already reach. The internal role that supplies `root` is applied only
to the short-lived session; do not assign it to users or show it in user-facing
instructions.

- A request needs a reason, names one immutable node ID, and is pending for one
  hour from creation. Requests for different nodes are independent, but a
  pending or approved request blocks another request for the same node. A new
  request is possible after denial or expiry, except that a session already
  activated from a later-denied request must be ended (or expire) first.
- A `super-admin` reviews in **Zero Trust Access > Requests**. The role needs
  `list`, `read`, and `update` on `access_request`; review is MFA-protected.
  The Requests view refreshes every three seconds and immediately after an
  action. It shows the current pending, approved, and denied states; a denial
  wins over an approval.
- The first approval starts the one-hour root window. Activating it renews the
  browser session without a logout, then requires a new SSH connection as
  `root`. Use **End root access** to switch the browser session back to normal
  roles. Existing SSH connections are not elevated.
- The internal role uses only stock role syntax and permits `root` generally at
  the role-label layer. The server writes the approved node's exact immutable
  resource ID only to the SSH certificate's allowed-resource fields, which
  stock nodes enforce. The TLS/web identity intentionally has no allowed
  resource IDs, so ordinary nodes, apps, and desktops remain visible. While
  Rent-a-Root is active, the normal Connect menu hides `root`; use the
  dedicated root action. A super admin with permanent root permission still
  sees `root` there. Root SCP/SFTP is
  usable only during its certificate window. The `cloud-read-access` base-role
  policy also permits ordinary-session file copy, so this does not make file
  copy globally exclusive to the root window. The documented eligible-role
  combination disables agent forwarding; Teleport OR-combines that option, so
  operators must ensure no additional active role enables it. Command and
  network recording remains enabled. Denying an already-issued request does
  not alter the issued certificate, but it creates an access-request lock that
  disconnects SSH/SCP/SFTP connections using that approval. The lock expires
  with the original one-hour access window and does not affect ordinary SSH
  sessions, the browser session, or later requests, which use different request
  IDs.

The deployment has one root cluster. Requests through a leaf cluster are
rejected. The `ssh-access-watcher` rejects `root`, selected deployment service
accounts, and malformed or unsafe `vs-user` labels, so it cannot add root to
the shared `ssh-access` role. It is not a complete Linux service-account
detector: dynamically named service accounts remain a residual risk and need
operator review before roles are applied.

This is a server-only rollout: existing stock 18.10 VS nodes using the old
installer labels (`vs-id`, `vs-user`, and `env`) work unchanged. Do **not**
rerun `deploy/vs/setup.sh` or add a node label. Reapply
`deploy/server/roles/rent-a-root.yaml`, then rebuild and restart the server
deployment so the SSH certificate change is active.

If activation fails, refresh the request status and complete a fresh MFA prompt;
if the approval or certificate has expired, use **End root access** (or sign in
again normally) and submit a new request. Creation emits an access-request
create event; approval and denial through this endpoint emit access-request
update events. Renewal has no separate use event; subsequent SSH events carry
the active request ID. See the [Rent-a-Root operator guide](../../docs/pages/identity-governance/access-requests/rent-a-root.mdx)
for the full lifecycle and source-build release requirements.

## Automation: ssh-access-watcher

- Small Go daemon (`automation/ssh-access-watcher/`), runs as its own
  systemd service on the server host.
- Watches Teleport node registrations; when a VS joins with a `vs-user`
  label not already in `ssh-access`'s logins, appends it and re-applies the
  role automatically. No manual role edit needed when a new VS comes
  online.
- Authenticates to the cluster with a signed identity file
  (`secrets/identity`), **not** a join token — that identity is only valid
  against the CA that signed it.
- **Gotcha**: any time the cluster CA changes (fresh `teleport_data`
  volume — full rebuild/reset), this identity goes stale exactly like a
  VS's cached identity does. `bake.sh` refreshes it on every run: ensures
  the `ssh-access-watcher` Teleport user exists, re-signs the identity, and
  `docker cp`s it out of the container to the host-side `secrets/` dir.
  Re-run `install.sh` afterward (or just re-run `setup.sh`) so the service
  picks up the fresh identity — `install.sh` always restarts it.

## Troubleshooting (real issues hit building this)

- **`useradd` exit 4 / "UID not unique"**: caused by running with `sudo` —
  it resets `$(id -u)` to 0, breaking a build step. Run as plain
  `bash setup.sh` (needs the `docker` group only).
- **Container name/port conflicts with an old cluster**: the container is
  named `teleport_deployment` (not `teleport`) specifically to avoid
  clashing with a stale leftover container.
- **Healthcheck never passes despite Teleport logging a healthy startup**:
  a container object created during an earlier failed run (e.g. a port
  conflict) can be `start`ed again but never actually get its ports bound —
  Docker binds ports at container *create* time, not start time. Fix:
  `docker compose down` then a fresh `docker compose up -d --build`.
- **VS shows "bad certificate" / connection reset after a rebuild**:
  expected — a fresh volume means a fresh CA. Needs a VS-side
  `uninstall.sh` + `setup.sh` rejoin.
- **Debian mirror timeouts during build** (`deb.debian.org` unreachable):
  root cause of an entire abandoned build approach (the official
  `build.assets` Docker build). This Dockerfile deliberately avoids
  Debian's mirror network entirely (Ubuntu apt + go.dev/rustup.rs/nodejs.org
  direct downloads) — seeing mirror timeouts again means something drifted
  back toward the abandoned path.

## What's been done so far

- Forked `switchontech/teleport`, moved off unstable `master`
  (`19.0.0-prealpha.2`) onto stable `v18.10.0` — matches the VS nodes'
  official Teleport version.
- Replaced the official `build.assets` Docker build path (unfixable Debian
  mirror connectivity in this environment) with a hand-rolled two-stage
  Dockerfile that never touches Debian's mirrors.
- Consolidated all deployment tooling — previously split across an outer
  `teleport_deployment/` wrapper repo + git submodule — into this fork
  itself, under `deploy/server/` + `deploy/vs/`. The outer repo's old
  copies are still present but unused, kept only until this setup is
  confirmed fully working end-to-end.
- Designed and implemented the 4-role RBAC model above, replacing two
  earlier designs that were tried and explicitly rejected: per-VS custom
  roles, and per-user trait-based login management.
- Built `ssh-access-watcher` to automate the one recurring manual step
  (adding a new VS's login to `ssh-access`), including handling its own
  identity going stale on cluster CA resets.
