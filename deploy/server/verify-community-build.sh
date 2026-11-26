#!/usr/bin/env bash
# Verifies the engineering boundary for this source-built OSS deployment.
# It is not a legal-compliance determination.
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: verify-community-build.sh [--expected-revision SHA] [--binary PATH | --image IMAGE]
       verify-community-build.sh --self-test

Checks the source build boundary and, when supplied, the built Teleport binary
or OCI image. This is an engineering check, not a legal-compliance audit.
EOF
}

die() {
  echo "ERROR: $*" >&2
  exit 1
}

is_sha() {
  [[ "$1" =~ ^[0-9a-f]{40}$ ]]
}

artifact_reports_revision() {
  local version_output="$1" revision="$2"
  grep -qE "git:${revision}([[:space:]]|$)" <<<"$version_output"
}

artifact_has_version_output() {
  [[ -n "$1" ]]
}

has_enterprise_import() {
  grep -qE '"github\.com/gravitational/teleport/e/' -- "$1" ||
    grep -qE "from[[:space:]]+['\"]e-teleport/" -- "$1"
}

check_rent_a_root_imports() {
  local file
  while IFS= read -r -d '' file; do
    [[ "$file" == 'deploy/server/verify-community-build.sh' ]] && continue
    if grep -qiE 'rent[-_]?a[-_]?root|rent_a_root|rentaroot' -- "$file" &&
      has_enterprise_import "$file"; then
      return 1
    fi
  done < <(git ls-files -co --exclude-standard -z -- '*.go' '*.ts' '*.tsx' '*.js' '*.jsx' '*.sh')
}

run_self_test() {
  local fixture_dir revision
  fixture_dir="$(mktemp -d)"
  trap 'rm -rf "${fixture_dir:-}"' EXIT
  revision=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa

  # --help exits after parsing, so these exercise combined value options
  # without requiring a binary or OCI image.
  "$script_path" --expected-revision "$revision" --binary "$fixture_dir/not-a-binary" --help >/dev/null
  "$script_path" --expected-revision "$revision" --image source-offer-parser-fixture --help >/dev/null

  artifact_reports_revision "Teleport v18.0.0 git:$revision" "$revision" || die "matching artifact revision fixture failed"
  ! artifact_has_version_output "" || die "empty artifact version fixture passed unexpectedly"
  ! artifact_reports_revision "Teleport v18.0.0" "$revision" || die "missing artifact revision fixture passed unexpectedly"
  ! artifact_reports_revision "Teleport v18.0.0 git:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" "$revision" || die "mismatched artifact revision fixture passed unexpectedly"

  printf '%s\n' '// RentARoot' > "$fixture_dir/clean.go"
  ! has_enterprise_import "$fixture_dir/clean.go" || die "clean import fixture failed"

  printf '%s\n%s\n' '// RentARoot' 'import "github.com/gravitational/teleport/e/lib/auth"' > "$fixture_dir/go.go"
  has_enterprise_import "$fixture_dir/go.go" || die "Go Enterprise import fixture passed unexpectedly"

  printf '%s\n%s\n' '// rent-a-root' "import x from 'e-teleport/RentARoot';" > "$fixture_dir/ui.ts"
  has_enterprise_import "$fixture_dir/ui.ts" || die "UI Enterprise import fixture passed unexpectedly"

  echo "PASS: import detection, option parsing, and artifact revision self-tests passed."
}

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
script_path="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/$(basename "${BASH_SOURCE[0]}")"
binary=""
expected_revision=""
image=""
self_test=false

while (($#)); do
  case "$1" in
    --binary)
      [[ $# -ge 2 ]] || die "--binary requires a path"
      binary="$2"
      shift 2
      ;;
    --expected-revision)
      [[ $# -ge 2 ]] || die "--expected-revision requires a SHA"
      expected_revision="$2"
      shift 2
      ;;
    --image)
      [[ $# -ge 2 ]] || die "--image requires an image name"
      image="$2"
      shift 2
      ;;
    --self-test)
      self_test=true
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *) die "unknown argument: $1" ;;
  esac
done

$self_test && {
  [[ -z "$binary" && -z "$image" && -z "$expected_revision" ]] || die "--self-test takes no other arguments"
  run_self_test
  exit 0
}

[[ -z "$binary" || -z "$image" ]] || die "choose --binary or --image, not both"
[[ -z "$expected_revision" ]] || is_sha "$expected_revision" || die "expected revision must be a lowercase 40-character SHA"

cd "$repo_root"

dockerfile=deploy/server/Dockerfile
footer=web/packages/teleport/src/Navigation/Section.tsx
compose_file=deploy/server/docker-compose.yml
build_entrypoint=deploy/server/build-and-run.sh

grep -Fq 'https://github.com/switchontech/teleport' "$footer" || die "missing visible source-offer link in the AGPL footer"
grep -Fq 'sourceURL={sourceURL}' "$footer" || die "AGPL source link is not rendered in the footer"
grep -Fq "const injectedSourceOfferURL = '__TELEPORT_SOURCE_OFFER_URL__';" "$footer" || die "AGPL footer lacks its build-time source revision placeholder"
grep -Fq 'make TELEPORT_LDFLAGS= TOOLS_LDFLAGS=' "$dockerfile" || die "Docker build does not explicitly preserve modules.BuildOSS"
grep -Fxq 'ARG SOURCE_REVISION' "$dockerfile" || die "Docker build does not require a supplied source revision"
grep -Fq '__TELEPORT_SOURCE_OFFER_URL__' "$dockerfile" || die "Docker build does not inject the footer source revision"
grep -Fq 'https://github.com/switchontech/teleport/tree/$SOURCE_REVISION' "$dockerfile" || die "Docker footer source link is not revision-specific"
grep -Fq 'org.opencontainers.image.revision' "$dockerfile" || die "Docker image is missing a source revision label"
grep -Fq 'org.opencontainers.image.teleport.build-type=oss-source' "$dockerfile" || die "Docker image is missing its OSS source-build stamp"
grep -Fq 'SOURCE_REVISION: "${SOURCE_REVISION:-}"' "$compose_file" || die "Compose does not pass SOURCE_REVISION to the image build"
grep -Fq 'image: teleport_deployment:latest' "$compose_file" || die "Compose does not tag the documented deployment image"
grep -Fq 'git -C "$REPO_ROOT" rev-parse HEAD' "$build_entrypoint" || die "one-shot build does not derive SOURCE_REVISION from the checkout"
grep -Fq 'export SOURCE_REVISION' "$build_entrypoint" || die "one-shot build does not export SOURCE_REVISION to Compose"
grep -Fq 'check_source_tree' "$build_entrypoint" || die "one-shot build does not require a clean source tree"
grep -Fq 'git -C "$REPO_ROOT" diff --quiet' "$build_entrypoint" || die "one-shot build does not reject unstaged source changes"
grep -Fq 'git -C "$REPO_ROOT" diff --cached --quiet' "$build_entrypoint" || die "one-shot build does not reject staged source changes"
grep -Fq 'git -C "$REPO_ROOT" ls-files --others --exclude-standard' "$build_entrypoint" || die "one-shot build does not reject untracked source changes"
if grep -nEi 'COPY .*\\.(lic|license)|TELEPORT_LICENSE' "$dockerfile"; then
  die "Docker build includes an Enterprise license input"
fi
check_rent_a_root_imports || die "rent-a-root workflow imports Enterprise source"

version_output=""
if [[ -n "$binary" ]]; then
  [[ -x "$binary" ]] || die "binary is not executable: $binary"
  [[ -n "$expected_revision" ]] || expected_revision="$(git rev-parse HEAD)"
  version_output="$("$binary" version)"
elif [[ -n "$image" ]]; then
  command -v docker >/dev/null || die "Docker is required for --image"
  image_revision="$(docker image inspect -f '{{ index .Config.Labels "org.opencontainers.image.revision" }}' "$image")"
  is_sha "$image_revision" || die "image is missing an immutable source revision label"
  if [[ -n "$expected_revision" ]]; then
    [[ "$image_revision" == "$expected_revision" ]] || die "image revision label does not match the expected revision"
  else
    expected_revision="$image_revision"
  fi
  [[ "$(docker image inspect -f '{{ index .Config.Labels "org.opencontainers.image.source" }}' "$image")" == 'https://github.com/switchontech/teleport' ]] || die "image source label is not this fork"
  [[ "$(docker image inspect -f '{{ index .Config.Labels "org.opencontainers.image.teleport.build-type" }}' "$image")" == 'oss-source' ]] || die "image is not marked as an OSS source build"
  [[ "$(docker image inspect -f '{{ index .Config.Labels "org.opencontainers.image.licenses" }}' "$image")" == 'AGPL-3.0-or-later' ]] || die "image is missing its AGPL source-build label"
  version_output="$(docker run --rm --entrypoint /usr/local/bin/teleport "$image" version)"
fi

if [[ -n "$binary" || -n "$image" ]]; then
  artifact_has_version_output "$version_output" || die "artifact produced no version output"
  if grep -qiE 'Teleport Enterprise|Enterprise Edition' <<<"$version_output"; then
    die "artifact identifies itself as an Enterprise edition"
  fi
  artifact_reports_revision "$version_output" "$expected_revision" || die "artifact does not report the required source revision"
fi

echo "PASS: OSS source-build boundary checks passed${binary:+ for $binary}${image:+ for $image}."
