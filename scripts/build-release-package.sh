#!/usr/bin/env bash
set -euo pipefail
# Build only. The caller owns checkout and publication. Start with amd64; arm64 reuses its checked-out pins and capability manifests.
cd -- "$(dirname -- "$0")/.."
export GITHUB_WORKSPACE="$PWD"
: "${CALVER:?set CALVER to the requested package version}"
: "${RUNNER_TEMP:?set RUNNER_TEMP to an isolated build directory}"
case "${1:-}" in
amd64)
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
cat > "$RUNNER_TEMP/providers-plugin.sh" <<'SH'
set -eu
spec="$1"; p="${spec%@*}"
raw="$RUNNER_TEMP/$p.providers.raw"
./bin/charly-linux-amd64 __plugin-providers ".plugin-src/$p/candy/$p" > "$raw"
if grep -q '^command:' "$raw"; then
  # Pre-cutover welded release: its manifest still uses the retired
  # `command:` class and its kind/verb binaries cannot serve the
  # method-table transport. The new core reads role words only; map
  # its command word to `subcommand:` (the binary runs through the
  # CLI exec lane) and omit its non-command words until that plugin's
  # port release replaces its pin.
  grep '^command:' "$raw" | sed 's/^command:/subcommand:/' > "bin/plugins/$p.providers"
else
  cp "$raw" "bin/plugins/$p.providers"
fi
SH
# FOUR AT A TIME, not twelve in series: the clones are network-bound and the
# builds dominate the step's wall clock. Four keeps each `go build`'s own
# parallelism within the VM's shared 16 vCPU while co-tenant runners still
# have room.
xargs -r -P 4 -n 1 bash "$RUNNER_TEMP/clone-plugin.sh" < "$RUNNER_TEMP/plugins.txt"
xargs -r -P 4 -n 1 bash "$RUNNER_TEMP/build-plugin.sh" < "$RUNNER_TEMP/plugins.txt"
xargs -r -P 4 -n 1 bash "$RUNNER_TEMP/providers-plugin.sh" < "$RUNNER_TEMP/plugins.txt"
tar -czf charly-plugins-linux-amd64.tar.gz -C bin/plugins .
)
;;
arm64)
(
cd charly && GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -buildvcs=false -ldflags "-s -w -X main.BuildCalVer=${CALVER}" -o ../bin/charly-linux-arm64 .
)
(
set -euo pipefail
mkdir -p bin/plugins-arm64
grep -vE '^[[:space:]]*(#|$)' scripts/host-command-plugins.txt > "$RUNNER_TEMP/plugins.txt"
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
cp "bin/plugins/$p.providers" "bin/plugins-arm64/$p.providers"
SH
xargs -r -P 4 -n 1 bash "$RUNNER_TEMP/build-plugin-arm64.sh" < "$RUNNER_TEMP/plugins.txt"
tar -czf charly-plugins-linux-arm64.tar.gz -C bin/plugins-arm64 .
)
;;
*) printf "usage: %s amd64|arm64\n" "$0" >&2; exit 2 ;;
esac
