# VAE Application Access Specification

## Goal

Allow a user whose only permanent Teleport role is `vae` to receive temporary access to exactly one registered Linux noVNC application. A user with the `pm` role or `super-admin` role chooses the VAE user, application, reason, and TTL from a server-side Web UI.

## Required behavior

- This is Teleport Application Access. It must not grant SSH, node, database, Kubernetes, or Windows Desktop access.
- Before activation, a VAE user sees no Teleport resources.
- During a grant, a VAE user sees and can connect to only the granted application. Other applications and all nodes remain absent from API and UI results; direct URLs for other applications return access denied.
- A VAE user can have at most one pending or active application grant across the local cluster.
- PM chooses a TTL from 5 minutes through 3 hours. The server fixes expiry at grant creation time plus that duration, independently of PM session expiry, PM or VAE logout, and VS downtime. Logout or downtime does not pause, restart, or extend the countdown. A returning VAE can activate the same unexpired grant; an offline VS cannot connect until it returns. Explicit revocation still ends access early.
- Natural expiry disconnects an active noVNC WebSocket. Early revocation creates an access-request lock before deleting application sessions tied to that exact grant. Immediate cleanup and retries must preserve sessions for any replacement grant belonging to the same user.
- The grant and revocation mutations require Teleport's existing admin-action MFA verification.
- `pm` receives no generic user, role, access-request, lock, or app-session mutation permissions.
- `super-admin` can perform the same workflow through its existing unrestricted authority.
- Application eligibility is server-derived: local-cluster `app` resource, `env: plant`, non-empty `vs-id`, and no resource constraints or subresource.
- The browser never supplies roles, labels, annotations, public addresses, expiry timestamps, or cluster names.
- Existing VS configuration is unchanged. Application names and `vs-id` labels are assumed unique.
- Grant, activation, denial/revocation, expiry, actor, target user, application, reason, and TTL must be represented by existing access-request/session audit events without logging credentials or cookies.

## Roles

- `vae`: no resource access and no generic resource-management rules.
- `pm`: capability marker for the guarded VAE workflow only; no generic resource-management rules.
- `vae-app-access`: internal temporary role with `app_labels: {env: plant}`, app-server list/read, `max_session_ttl: 3h`, and `disconnect_expired_cert: true`. Certificate issuance must reject this role unless it is carried by one valid active VAE grant.

## User experience

- PM and super-admin see a **VAE Access** page containing eligible VAE users, eligible plant applications, requested TTL, mandatory reason, current grant, and revoke action.
- Only VAE users with an approved grant see an **Activate remote desktop** action on the shared Resources page. Activation renews the web session with the exact access-request ID, clears resource-kind, search, advanced-query, status, and pinned-only filters, and refreshes All Resources so the granted application appears. Only that app is authorized; clearing filters never broadens access.
- A second grant attempt returns a conflict until the current grant is revoked or expires.

## Out of scope

- Anonymous or link-only guest login.
- Changes to `deploy/vs/setup.sh`, x11vnc, websockify, or noVNC.
- Pixel/video recording of noVNC activity.
- Multiple simultaneous application grants per VAE user.
- Remote/leaf-cluster grants.
