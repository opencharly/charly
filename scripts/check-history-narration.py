#!/usr/bin/env python3
"""check-history-narration.py — the ratchet that keeps history out of guidance and comments.

THE RULE IS THE RULEBOOK'S, NOT A GUESS. `/charly-internals:guidance` rule 1 (present state
only): text describes what IS, true of the tree it ships in; history has one home, the squash
commit (D-CODE-4). A sentence narrating what was deleted, moved, renamed or done in an earlier
wave is a C1 finding. This gate makes that finding mechanical.

WHY A BASELINE AND NOT A CLEAN SWEEP IN THE GATE: the tree carries existing narration, so a
gate that started red would be useless. The baseline records each file's current count and the
gate ratchets in three directions:
  - a file NOT in the baseline with a hit FAILS (new narration),
  - a file whose count GREW FAILS (new narration in a known file),
  - a file whose count SHRANK FAILS (stale baseline: lower it in the same change).
Sweeping a file is therefore a one-line baseline change in the PR that sweeps it, and quality
never goes backwards.

SCOPE: tracked `*.md` and `*.go` files under the given root (default: the repo containing this
script), read through `git ls-files` so untracked scratch files never count. `vendor/`,
`testdata/` and `.build/` are excluded — fixtures may carry the phrases on purpose.

Usage:
  python3 scripts/check-history-narration.py [--root DIR] [--baseline FILE] [--update-baseline]
  python3 scripts/check-history-narration.py --self-test
"""

import argparse
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile

PATTERNS = [
    (r"\bDELETED\b", "DELETED (all caps)"),
    (r"K-wave", "K-wave"),
    (r"cone R\d", "cone R<n>"),
    (r"FLOOR-SLIM", "FLOOR-SLIM"),
    (r"\bthe former\b", "the former"),
    (r"\bformerly\b", "formerly"),
    (r"\bused to\b", "used to"),
    (r"\bwas (deleted|removed|retired)\b", "was deleted/removed/retired"),
    (r"\bwere (deleted|removed|retired)\b", "were deleted/removed/retired"),
    (r"#\d+ W\d", "#<n> W<n> (a wave label)"),
    (r"\bFLOOR-[A-Z]\b", "FLOOR-<letter>"),
    (r"\bCone [A-Z]\b", "Cone <letter>"),
]
COMPILED = [(re.compile(p), label) for p, label in PATTERNS]
SKIP_DIRS = ("vendor/", "testdata/", ".build/", "node_modules/")
DEFAULT_BASELINE = "scripts/history-narration-baseline.json"


def tracked_files(root):
    out = subprocess.run(
        ["git", "-C", root, "ls-files", "--", "*.md", "*.go"],
        check=True, capture_output=True, text=True,
    ).stdout.splitlines()
    return [f for f in out if not f.startswith(SKIP_DIRS)]


def scan(root, files):
    counts, hits = {}, []
    for rel in files:
        with open(os.path.join(root, rel), encoding="utf-8", errors="replace") as fh:
            for lineno, line in enumerate(fh, 1):
                for rx, label in COMPILED:
                    if rx.search(line):
                        counts[rel] = counts.get(rel, 0) + 1
                        hits.append((rel, lineno, label))
                        break  # one occurrence per line is enough to count and report
    return counts, hits


def load_baseline(path):
    if not os.path.exists(path):
        return {}
    with open(path, encoding="utf-8") as fh:
        return json.load(fh)


def report(counts, hits, baseline):
    failures = []
    for rel in sorted(counts):
        got = counts[rel]
        want = baseline.get(rel, 0)
        if got > want:
            failures.append((rel, f"count {got} > baseline {want}"))
    for rel in sorted(baseline):
        if baseline[rel] and counts.get(rel, 0) < baseline[rel]:
            failures.append((rel, f"count {counts.get(rel, 0)} < baseline {baseline[rel]} (stale baseline)"))
    first_hit = {}
    for rel, lineno, label in hits:
        first_hit.setdefault(rel, (lineno, label))
    for rel, msg in failures:
        lineno, label = first_hit.get(rel, ("?", "?"))
        print(f"FAIL  {rel}:{lineno}: {label} — {msg}")
    return failures


def self_test():
    tmp = tempfile.mkdtemp(prefix="history-narration-selftest-")
    root = os.path.join(tmp, "repo")
    os.makedirs(os.path.join(root, "scripts"))
    with open(os.path.join(root, "clean.md"), "w", encoding="utf-8") as fh:
        fh.write("The loader classifies every mapping as node-form.\n")
    with open(os.path.join(root, "red.md"), "w", encoding="utf-8") as fh:
        fh.write("The seam K-wave 2 removed is gone.\n")
        fh.write("Landed in #55 W3 B3.\n")
    with open(os.path.join(root, "red.go"), "w", encoding="utf-8") as fh:
        fh.write("// the former loader lived here\n")
        fh.write("// FLOOR-M residue\n")
        fh.write("// Cone A unit\n")
    subprocess.run(["git", "-C", root, "init", "-q"], check=True)
    subprocess.run(["git", "-C", root, "add", "-A"], check=True)

    def run(baseline):
        base = os.path.join(root, "baseline.json")
        with open(base, "w", encoding="utf-8") as fh:
            json.dump(baseline, fh)
        counts, hits = scan(root, tracked_files(root))
        return report(counts, hits, baseline)

    ok = True
    # New narration with no baseline: red, naming both files.
    fails = run({})
    ok &= len(fails) == 2 and any("red.md" in f[0] for f in fails) and any("red.go" in f[0] for f in fails)
    # Matching baseline: green.
    ok &= run({"red.md": 2, "red.go": 3}) == []
    # Growth in a known file: red.
    ok &= len(run({"red.md": 1, "red.go": 3})) == 1
    # Stale baseline (fewer hits than recorded): red.
    ok &= len(run({"red.md": 2, "red.go": 4})) == 1
    shutil.rmtree(tmp)
    print("PASS  self-test" if ok else "FAIL  self-test")
    return 0 if ok else 1


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--root", default=os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
    ap.add_argument("--baseline", default=None)
    ap.add_argument("--update-baseline", action="store_true")
    ap.add_argument("--self-test", action="store_true")
    args = ap.parse_args()
    if args.self_test:
        return self_test()
    root = os.path.abspath(args.root)
    baseline_path = os.path.join(root, args.baseline or DEFAULT_BASELINE)
    counts, hits = scan(root, tracked_files(root))
    if args.update_baseline:
        with open(baseline_path, "w", encoding="utf-8") as fh:
            json.dump(dict(sorted(counts.items())), fh, indent=2)
            fh.write("\n")
        print(f"wrote {len(counts)} file(s) to {baseline_path}")
        return 0
    failures = report(counts, hits, load_baseline(baseline_path))
    if failures:
        print(f"\n{len(failures)} file(s) narrate history; state present facts or lower the baseline.")
        return 1
    print(f"OK  {len(counts)} file(s) with narration, all at baseline")
    return 0


if __name__ == "__main__":
    sys.exit(main())
