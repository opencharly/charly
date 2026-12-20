#!/usr/bin/env bash
set -euo pipefail
# Build only. The caller supplies capability manifests and owns publication.
# Run amd64-build before either archive; arm64 uses the same pinned source checkouts.
cd -- "$(dirname -- "$0")/.."
export GITHUB_WORKSPACE="$PWD"
: "${CALVER:?set CALVER to the requested package version}"
: "${RUNNER_TEMP:?set RUNNER_TEMP to an isolated build directory}"
# Run amd64-build first to create the pin list and shared source checkouts in this workspace.
check_package_inputs() {
    local manifest_dir="$1" system_list="$2" spec
    test -s "$system_list" || { printf 'missing or empty system plugin list: %s\n' "$system_list" >&2; return 1; }
    test -s "$RUNNER_TEMP/plugins.txt" || { printf 'missing package pin list; run amd64-build first\n' >&2; return 1; }
    while IFS= read -r spec; do
        test -s "$manifest_dir/${spec%@*}.providers" || { printf 'missing or empty provider manifest for %s\n' "$spec" >&2; return 1; }
    done < "$RUNNER_TEMP/plugins.txt"
}
case "${1:-}" in
amd64-build)
(
cd charly && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -buildvcs=false -ldflags "-s -w -X main.BuildCalVer=${CALVER}" -o ../bin/charly-linux-amd64 .
)
(
set -euo pipefail
mkdir -p bin/plugins .plugin-src
grep -vE '^[[:space:]]*(#|$)' scripts/host-command-plugins.txt > "$RUNNER_TEMP/plugins.txt"
# Each welded plugin lives in its OWN repo; clone it at its pinned tag and
# build the candy from there.
cat > "$RUNNER_TEMP/clone-plugin.sh" <<'SH'
set -eu
spec="$1"; p="${spec%@*}"; ref="${spec#*@}"
[ "$p" != "$ref" ] || { echo "host-command-plugins.txt: $spec is not <name>@<tag>" >&2; exit 1; }
git clone --quiet --depth 1 --branch "$ref" "https://github.com/opencharly/$p.git" ".plugin-src/$p"
SH
cat > "$RUNNER_TEMP/build-plugin.sh" <<'SH'
set -eu
spec="$1"; p="${spec%@*}"
d=".plugin-src/$p/candy/$p"
t="."; [ -d "$d/cmd/serve" ] && t="./cmd/serve"
( cd "$d" && GOWORK=off GOOS=linux GOARCH=amd64 CGO_ENABLED=0 \
    go build -buildvcs=false -trimpath -ldflags "-s -w" \
    -o "$GITHUB_WORKSPACE/bin/plugins/$p" "$t" )
SH
# FOUR AT A TIME, not twelve in series: the clones are network-bound and the
# builds dominate the step's wall clock. Four keeps each `go build`'s own
# parallelism within the VM's shared 16 vCPU while co-tenant runners still
# have room.
xargs -r -P 4 -n 1 bash "$RUNNER_TEMP/clone-plugin.sh" < "$RUNNER_TEMP/plugins.txt"
xargs -r -P 4 -n 1 bash "$RUNNER_TEMP/build-plugin.sh" < "$RUNNER_TEMP/plugins.txt"
)
;;
amd64-archive)
manifest_dir="${2:?provide the capability manifest directory}"
system_list="${3:?provide the system plugin list}"
check_package_inputs "$manifest_dir" "$system_list"
stage="$(mktemp -d "$RUNNER_TEMP/amd64-bundle.XXXXXX")"
trap 'rm -rf -- "$stage"' EXIT
while IFS= read -r spec; do
    plugin="${spec%@*}"
    manifest="$manifest_dir/$plugin.providers"
    cp -- "bin/plugins/$plugin" "$manifest" "$stage/"
done < "$RUNNER_TEMP/plugins.txt"
cp -- "$system_list" "$stage/charly-system.yml"
tar -czf charly-plugins-linux-amd64.tar.gz -C "$stage" .
;;
arm64)
export CHARLY_PACKAGE_MANIFEST_DIR="${2:?provide the capability manifest directory}"
system_list="${3:?provide the system plugin list}"
check_package_inputs "$CHARLY_PACKAGE_MANIFEST_DIR" "$system_list"
(
cd charly && GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -buildvcs=false -ldflags "-s -w -X main.BuildCalVer=${CALVER}" -o ../bin/charly-linux-arm64 .
)
(
set -euo pipefail
mkdir -p bin/plugins-arm64
# The amd64 step already cloned each repo at its pin into .plugin-src; reuse
# that checkout so both arches build the SAME commit, not two resolutions.
cat > "$RUNNER_TEMP/build-plugin-arm64.sh" <<'SH'
set -eu
spec="$1"; p="${spec%@*}"
d=".plugin-src/$p/candy/$p"
t="."; [ -d "$d/cmd/serve" ] && t="./cmd/serve"
( cd "$d" && GOWORK=off GOOS=linux GOARCH=arm64 CGO_ENABLED=0 \
    go build -buildvcs=false -trimpath -ldflags "-s -w" \
    -o "$GITHUB_WORKSPACE/bin/plugins-arm64/$p" "$t" )
manifest="$CHARLY_PACKAGE_MANIFEST_DIR/$p.providers"
cp -- "$manifest" "bin/plugins-arm64/$p.providers"
SH
xargs -r -P 4 -n 1 bash "$RUNNER_TEMP/build-plugin-arm64.sh" < "$RUNNER_TEMP/plugins.txt"
cp -- "$system_list" bin/plugins-arm64/charly-system.yml
tar -czf charly-plugins-linux-arm64.tar.gz -C bin/plugins-arm64 .
)
;;
*) printf "usage: %s amd64-build | amd64-archive MANIFEST_DIR SYSTEM_LIST | arm64 MANIFEST_DIR SYSTEM_LIST\n" "$0" >&2; exit 2 ;;
esac
