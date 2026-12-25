---
name: charly-version
description: |-
  Show charly CLI version information — `charly version` or checking the installed charly version. Named `charly-version` (not `version`).
---

# charly version -- CLI Version

## Overview

Displays the installed version of the charly CLI binary.

## Quick Reference

| Action | Command | Description |
|--------|---------|-------------|
| Show version | `charly version` | Print charly version string |

## Usage

```bash
charly version
```

## Testing Note

`charly version` writes the CalVer tag to **stdout** via `fmt.Println`.
Declarative tests should match `stdout:` — for example:

```yaml
- check: charly version prints a CalVer build stamp on stdout
  command: charly version
  exit_status: 0
  stdout:
    - matches: "[0-9]{4}\\.[0-9]+"
```

## Cross-References

- `/charly-core:charly-doctor` -- Full host dependency and health check
- `/charly-build:settings` — runtime config where `secret_backend` and other settings live
- `/charly-image:image` — build-mode family that stamps CalVer tags matching this version
- `/charly-check:check` — declarative testing framework
- `/charly-internals:go` — `charly/version.go`, the stamp and `CharlyVersion`; `main.go` `VersionCmd.Run` using `fmt.Println`
