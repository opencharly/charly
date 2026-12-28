#!/usr/bin/env bash
# check-release.sh <binary>: a release may be published only if its binary works alone.
#
# It runs `box validate` as the gate and a new user do: with no other program on PATH, no network, no
# configuration and no `plugin:` in the project, so that only the built-in plugins serve its words
# (D-PLUG-11). The project below uses each of them. Then each broken copy has to be refused, with what
# is wrong in it: a check that lets everything pass is no check.
set -euo pipefail

binary=$(realpath -- "${1:?usage: check-release.sh <binary>}")
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
mkdir "$work/none"

charly() {
  local project=$1; shift
  (cd "$project" && env -i HOME="$work/home" TMPDIR="$work" PATH="$work/none" \
    HTTPS_PROXY=http://127.0.0.1:9 HTTP_PROXY=http://127.0.0.1:9 "$binary" "$@") 2>&1
}

# project <directory>: a project that is right.
project() {
  mkdir -p "$1/.agents/skills/shop"
  printf -- '---\nname: shop\ndescription: How the shop is run.\n---\n\n# Shop\n' >"$1/.agents/skills/shop/SKILL.md"
  printf '#!/bin/sh\nexit 0\n' >"$1/guard.sh"
  cat >"$1/charly.yml" <<'YML'
repo: example/shop
arch:
  os:
    description: Arch Linux.
    family: arch
    package_manager: pacman
    init: {container: supervisord, system: systemd}
supervisord:
  init: {description: The service manager of a container., format: supervisord}
systemd:
  init: {description: The service manager of a machine., format: systemd}
arch-image:
  source:
    description: The image a box starts from.
    oci: quay.io/archlinux/archlinux
    os: arch
tools:
  description: A tool, and the check that it is there.
  package: [jq]
  need:
    parameter: {size: {one_of: [small, large]}}
    cpu: {core: {count: 2}}
    memory: {ram: {size: 1G}}
    storage: {root: {size: 5G}}
    isolation: {userns: {}}
    privilege: {rootful: {}}
    outbound: {internet: {}}
    gpu: {nvidia: {memory: 8G}}
  provide:
    network: {backend: {}}
    endpoint: {page: {port: 8080, protocol: http}}
    env: {SHOP_NAME: {value: corner}}
  use:
    harness: {clerk: {}}
    device: {kvm: {}}
    secret: {shop-token: {}}
  step:
    - check: jq answers
      command: jq --version
      stdout: {contains: jq}
    - check: the bus has a name
      dbus: {name: {name: org.freedesktop.DBus}}
    - check: the browser names its tab
      cdp: {status: {endpoint: page}}
    - check: a file is there
      file: {path: /etc/hostname}
    - check: a user exists
      user: {name: root}
    - check: a group exists
      group: {name: root}
    - check: a service runs
      service: {name: cron}
    - check: a process runs
      process: {name: init}
    - check: a port listens
      port: {port: 8080}
    - check: a package is installed
      package: {name: jq}
    - check: a kernel parameter is set
      kernel_param: {name: kernel.hostname}
    - check: a path is mounted
      mount: {path: /}
    - check: a name resolves
      dns: {name: localhost}
    - check: an interface is up
      interface: {name: lo}
    - check: the server answers
      http: {endpoint: page, status: 200}
    - check: the screen can be seen
      display: {status: {}}
    - check: the server offers a tool
      mcp: {tool: {endpoint: page, name: stock}}
web:
  description: A box with the tool.
  from: arch-image
  require: [tools]
  use:
    network: {backend: {}}
packages:
  builder: {description: Builds the npm packages of a box., manager: {npm: web}}
shop:
  skill: {description: How the shop is run., location: .agents/skills/shop/SKILL.md, family: core, owner: tools}
guard:
  hook: {description: Looks at a command before it runs., location: guard.sh, event: pre_tool_use, matcher: Bash}
stock:
  volume: {description: What outlives the shop.}
clerk:
  harness: {description: A program that works on a prompt., argv: [clerk]}
nightly:
  pipeline:
    description: Looks at the shop every night.
    schedule: {cron: 0 3 * * *}
    stage:
      look: {step: [{check: the shop is there, command: 'true'}]}
site:
  doc: {description: The pages of the shop., projection: [landing]}
YML
}

# refused <what is wrong> <sed expression that makes it wrong> <the text the error has to hold>
refused() {
  local broken
  broken=$(mktemp -d "$work/broken.XXXXXX")
  project "$broken"
  sed -i "$2" "$broken/charly.yml"
  if cmp -s "$broken/charly.yml" "$work/right/charly.yml"; then
    echo "::error::the project did not change for: $1" >&2
    exit 1
  fi
  if out=$(charly "$broken" box validate); then
    echo "::error::box validate accepts a project that is wrong: $1" >&2
    exit 1
  fi
  if ! grep -qF -- "$3" <<<"$out"; then
    printf '%s\n' "$out" "::error::box validate refuses it for another reason than: $1" >&2
    exit 1
  fi
  echo "refused: $1"
}

project "$work/right"
charly "$work/right" --help >"$work/help" || { cat "$work/help"; exit 1; }
charly "$work/right" box --help >"$work/help" || { cat "$work/help"; exit 1; }
if ! out=$(charly "$work/right" box validate); then
  printf '%s\n' "$out" "::error::box validate refuses a project that is right" >&2
  exit 1
fi
echo "accepted: a project that is right"

# A new project and a new candy, made and validated by the binary alone (D-PLUG-11).
mkdir -p "$work/new"
if ! out=$( (cd "$work/new" && env -i HOME="$work/home" TMPDIR="$work" PATH="$work/none" \
  HTTPS_PROXY=http://127.0.0.1:9 HTTP_PROXY=http://127.0.0.1:9 "$binary" box new project shop) 2>&1); then
  printf '%s\n' "$out" "::error::box new project failed with the binary alone" >&2
  exit 1
fi
if ! out=$(charly "$work/new/shop" box new candy my-candy); then
  printf '%s\n' "$out" "::error::box new candy failed with the binary alone" >&2
  exit 1
fi
if ! out=$(charly "$work/new/shop" box validate); then
  printf '%s\n' "$out" "::error::box validate refuses a project made by box new project and box new candy" >&2
  exit 1
fi
echo "accepted: a new project and its candy made and validated with the binary alone"

line() { awk -v text="$1" 'index($0, text) {print "charly.yml:" NR; exit}' "$work/right/charly.yml"; }
refused 'a field no candy has' 's/package: \[jq\]/pakcage: [jq]/' "$(line 'package: [jq]')"
refused 'a check with a wrong value' 's/command: jq --version/command: {command: jq}/' "$(line 'command: jq')"
refused 'a word nobody serves' 's/command: jq --version/comand: jq --version/' "$(line 'command: jq')"
refused 'a box that starts from nothing' 's/from: arch-image/from: arch-imag/' "$(line 'from: arch-image')"
refused 'an os with an unknown field' 's/family: arch$/famly: arch/' "$(line 'family: arch')"
refused 'a builder of a box that does not exist' 's/{npm: web}/{npm: wab}/' "$(line '{npm: web}')"
refused 'a secret with a wrong field' 's/{shop-token: {}}/{shop-token: {value: x}}/' "$(line 'shop-token')"
refused 'a parameter without its choices' 's/{one_of: \[small, large\]}/{}/' "$(line 'parameter: {size')"
refused 'a number of cores that is none' 's/{count: 2}/{count: two}/' "$(line 'cpu: {core')"
refused 'an unknown kind of memory' 's/memory: {ram:/memory: {rom:/' "$(line 'memory: {ram')"
refused 'storage without its size' 's/{root: {size: 5G}}/{root: {}}/' "$(line 'storage: {root')"
refused 'an unknown isolation' 's/{userns: {}}/{usrns: {}}/' "$(line 'isolation: {userns')"
refused 'a privilege by the name of a capability' 's/{rootful: {}}/{SYS_ADMIN: {}}/' "$(line 'privilege: {rootful')"
refused 'an outbound address' 's/{internet: {}}/{example.com: {}}/' "$(line 'outbound: {internet')"
refused 'a network with an address' 's/network: {backend: {}}$/network: {backend: {subnet: 10.0.0.0\/8}}/' "$(line 'network: {backend')"
refused 'an unknown maker of a graphics card' 's/gpu: {nvidia:/gpu: {nvidea:/' "$(line 'gpu: {nvidia')"
refused 'an endpoint without its port' 's/{port: 8080, protocol: http}/{protocol: http}/' "$(line 'endpoint: {page')"
refused 'a variable without its value' 's/{SHOP_NAME: {value: corner}}/{SHOP_NAME: {}}/' "$(line 'env: {SHOP_NAME')"
refused 'a pipeline at a time that is none' 's/cron: 0 3/cron: at 3 o clock/' "$(line 'schedule: {cron')"
refused 'a stage after one that does not exist' "s/look: {step:/look: {after: [lok], step:/" 'names "lok", which is no stage of this pipeline'
refused 'the use of a harness that does not exist' 's/harness: {clerk: {}}/harness: {clark: {}}/' "$(line 'harness: {clerk')"
refused 'a device that does not exist' 's/device: {kvm: {}}/device: {kvn: {}}/' "$(line 'device: {kvm')"
refused 'a bus check of an unknown bus' 's/{name: org.freedesktop.DBus}/{name: org.freedesktop.DBus, bus: sesion}/' "$(line 'dbus: {name')"
refused 'a browser check without an endpoint' 's/{endpoint: page}/{}/' "$(line 'cdp: {status')"
refused 'a click where a check only looks' 's/display: {status: {}}/display: {click: {x: 1, y: 1}}/' "$(line 'display: {status')"
refused 'a server check without an endpoint' 's/{endpoint: page, name: stock}/{name: stock}/' "$(line 'mcp: {tool')"
refused 'a volume of an unknown type' 's/{description: What outlives the shop.}/{description: What outlives the shop., type: bnd}/' "$(line 'volume: {description')"
refused 'a harness without its command' 's/, argv: \[clerk\]//' "$(line 'harness: {description')"
refused 'a hook on an event that does not exist' 's/pre_tool_use/PreToolUse/' "$(line 'pre_tool_use')"
refused 'a page that does not exist' 's/\[landing\]/[nothing]/' "$(line '[landing]')"
refused 'a skill whose file is not there' 's#shop/SKILL.md#other/SKILL.md#' 'there is no file at its location .agents/skills/other/SKILL.md'

# The result of a load is kept (D-LOAD-4). Without one of its files it is another load.
rm "$work/right/.agents/skills/shop/SKILL.md"
if out=$(charly "$work/right" box validate) || ! grep -qF 'there is no file at its location' <<<"$out"; then
  printf '%s\n' "$out" "::error::box validate accepts a project whose skill file was deleted after it passed" >&2
  exit 1
fi
echo "refused: a skill whose file was deleted after the project passed"
