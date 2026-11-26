#!/bin/bash
# One-shot build + run for the Teleport server.
#
# Build + run both happen inside `docker compose up --build`: the Dockerfile
# is 4-stage — builder installs the pinned Go/Rust/Node toolchain, ui-builder
# compiles the frontend, binaries compiles teleport/tctl/tsh (embedding the
# frontend via go:embed), and the final stage is a thin runtime image with
# just the compiled binaries. No `target:` is set in docker-compose.yml, so
# this always builds through to that final stage. Toolchain installs go
# through Ubuntu's own apt + vendor-direct downloads (go.dev, rustup.rs,
# nodejs.org via nvm), not Debian's mirror network — deliberately avoids a
# known connectivity problem some networks have reaching deb.debian.org.
#
# Supervision: docker-compose.yml sets `restart: unless-stopped` — that's
# the crash/reboot recovery, no systemd unit needed for Teleport itself.
#
# Usage: bash build-and-run.sh   (do NOT run with sudo — see note below)
# Re-run anytime after a code change in teleport/ to rebuild + redeploy.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"

log()  { echo "==> $*"; }
die()  { echo "ERROR: $*" >&2; exit 1; }

check_source_tree() {
    git -C "$REPO_ROOT" diff --quiet || die "refusing release build: tracked source has unstaged changes"
    git -C "$REPO_ROOT" diff --cached --quiet || die "refusing release build: tracked source has staged changes"
    if git -C "$REPO_ROOT" ls-files --others --exclude-standard | grep -q .; then
        die "refusing release build: source has untracked files"
    fi
}

prepare_source_revision() {
    local checkout_revision
    checkout_revision="$(git -C "$REPO_ROOT" rev-parse HEAD)"
    if [[ -n "${SOURCE_REVISION:-}" && "$SOURCE_REVISION" != "$checkout_revision" ]]; then
        die "SOURCE_REVISION must match the clean checkout's HEAD"
    fi
    SOURCE_REVISION="${SOURCE_REVISION:-$checkout_revision}"
    [[ "$SOURCE_REVISION" =~ ^[0-9a-f]{40}$ ]] || die "SOURCE_REVISION must be a lowercase 40-character Git SHA"
    export SOURCE_REVISION
}

[[ $EUID -eq 0 ]] && die "Don't run this with sudo — just: bash build-and-run.sh (needs the docker group, not root)."

if [[ "${1:-}" == "--check-source-tree" ]]; then
    [[ $# -eq 1 ]] || die "--check-source-tree takes no other arguments"
    check_source_tree
    prepare_source_revision
    log "Source tree is clean for a release build."
    exit 0
fi
[[ $# -eq 0 ]] || die "usage: bash build-and-run.sh [--check-source-tree]"

log "[1/6] Checking .env"
if [[ ! -f "$SCRIPT_DIR/.env" ]]; then
    cp "$SCRIPT_DIR/.env.example" "$SCRIPT_DIR/.env"
    log "  Created .env from .env.example — edit it then re-run."
    exit 0
fi

check_source_tree

# The Docker build context intentionally excludes .git. Preserve a caller- or
# release-supplied immutable revision only after the copied source is clean.
prepare_source_revision

log "[2/6] Building + starting Teleport (first run: ~15-20 min; later runs reuse Docker's layer + BuildKit cache mounts for the Go build)"
cd "$SCRIPT_DIR"
docker compose up -d --build

log "  Waiting for Teleport to be healthy..."
# shellcheck source=/dev/null
source "$SCRIPT_DIR/.env"
for i in $(seq 1 90); do
    if curl -sk "https://localhost:${WEB_PORT:-3080}/webapi/ping" | grep -q '"auth"'; then
        break
    fi
    sleep 10
    [[ $i -eq 90 ]] && die "Teleport did not start after 15min. Check: docker compose logs"
done
log "  Teleport is up"

TCTL="docker compose exec -T teleport tctl"

log "[3/6] Applying roles"
bash "$SCRIPT_DIR/apply-roles.sh"

log "[4/6] Checking admin user"
if $TCTL get "user/${ADMIN_USER}" &>/dev/null; then
    log "  $ADMIN_USER already exists, skipping create-admin.sh"
else
    bash "$SCRIPT_DIR/create-admin.sh"
fi

log "[5/6] Baking current cluster values into ../vs/setup.sh + refreshing ssh-access-watcher identity"
bash "$SCRIPT_DIR/bake.sh"

log "[6/6] Installing ssh-access-watcher (needs root — will prompt for sudo)"
sudo bash "$SCRIPT_DIR/automation/ssh-access-watcher/install.sh"

echo ""
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
echo " Teleport running in Docker (restart: unless-stopped)"
echo " Web UI: https://${PUBLIC_ADDR:-localhost:3080}"
echo " Logs:   docker compose logs -f"
echo ""
echo " VS install is one-shot too — copy ../vs/setup.sh to a VS machine:"
echo "   scp ../vs/setup.sh user@vs-machine:~/"
echo "   sudo bash setup.sh"
echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
