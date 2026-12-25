#!/usr/bin/env bash
# scripts/check-repo-cache.sh — the ONE implementation behind every arm of the
# check-repo-cache-local bed.
#
# The bed proves that a repository, once fetched, is read from the content store and no host is asked
# again, and that each of the three ways of naming where it is kept is followed:
#
#   the XDG default            $XDG_CACHE_HOME/charly: the store `repository`, the files in `repos`
#   CHARLY_CACHE_DIR           <dir>: the same two below it
#   CHARLY_REPO_CACHE          the directory of the files ITSELF; the store stays below the cache root
#
# Every arm runs `charly box validate` twice on a project that imports a fixture repository. In the first
# run every `https://github.com/` address is a directory here with that repository. For the second run the
# directory is gone, so only the store can answer. The `miss` arm is the control: without the first run,
# the same command fails.
#
#   check-repo-cache.sh <xdg|cache-dir|repos-dir|miss> <charly-binary>
#
# The binary is an ARGUMENT, not an environment variable: a check step's command text
# has `${...}` expanded by the runner before the shell sees it, so a bare env var would
# be empty inside this script.
set -eu

arm=${1:?usage: check-repo-cache.sh <xdg|cache-dir|repos-dir|miss> <charly-binary>}
bin=${2:?usage: check-repo-cache.sh <arm> <charly-binary>}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

host="$tmp/host"
fixture="$host/opencharly/fixture.git"
mkdir -p "$fixture"
printf 'repo: opencharly/fixture\n' > "$fixture/charly.yml"
git -C "$fixture" init --quiet
git -C "$fixture" add charly.yml
git -C "$fixture" -c user.name=fixture -c user.email=fixture@example.org commit --quiet --message fixture
git -C "$fixture" tag v1.0.0

export GIT_CONFIG_COUNT=1
export GIT_CONFIG_KEY_0="url.file://$host/.insteadof"
export GIT_CONFIG_VALUE_0=https://github.com/

# The project whose import the arms resolve.
project="$tmp/project"
mkdir -p "$project"
printf "repo: opencharly/importer\nimport: {fixture: '@github.com/opencharly/fixture:v1.0.0'}\n" > "$project/charly.yml"

# answers <env assignment>... — the command under test.
answers() {
    env "$@" "$bin" -C "$project" box validate
}

# kept <store> <files> <env assignment>... — fetches, takes the host away, and asks again.
kept() {
    store=$1
    files=$2
    shift 2
    answers "$@"
    mv "$host" "$host-gone"
    answers "$@"
    if [ ! -f "$store/index.json" ] || [ ! -f "$(echo "$files"/*/fixture/charly.yml)" ]; then
        printf 'answered, but not from %s and %s\n' "$store" "$files" >&2
        exit 1
    fi
    printf 'answered without a host, from %s and %s\n' "$store" "$files"
}

case "$arm" in
xdg)
    kept "$tmp/charly/repository" "$tmp/charly/repos" XDG_CACHE_HOME="$tmp" CHARLY_CACHE_DIR= CHARLY_REPO_CACHE=
    ;;
cache-dir)
    kept "$tmp/cache/repository" "$tmp/cache/repos" CHARLY_CACHE_DIR="$tmp/cache" CHARLY_REPO_CACHE=
    ;;
repos-dir)
    kept "$tmp/cache/repository" "$tmp/files" CHARLY_CACHE_DIR="$tmp/cache" CHARLY_REPO_CACHE="$tmp/files"
    ;;
miss)
    mv "$host" "$host-gone"
    if out=$(answers CHARLY_CACHE_DIR="$tmp/cache" CHARLY_REPO_CACHE= 2>&1); then
        printf '%s\nanswered with an empty store and no host\n' "$out" >&2
        exit 1
    fi
    printf '%s\n' "$out"
    case "$out" in
    *"github.com/opencharly/fixture:v1.0.0: git ls-remote:"*)
        printf 'CONTROL: with an empty store the host is asked, and its silence is an error\n'
        ;;
    *)
        printf 'it failed for another reason, so the control shows nothing\n' >&2
        exit 1
        ;;
    esac
    ;;
*)
    printf 'unknown arm: %s\n' "$arm" >&2
    exit 2
    ;;
esac
