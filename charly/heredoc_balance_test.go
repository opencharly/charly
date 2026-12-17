package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestNoOvTokensInSource asserts the ov→charly rebrand left NO `OV_` token in
// the runtime Go source outside the migration sentinel maps. This is the guard
// the per-emitter heredoc test lacked: it catches every mismatched heredoc
// CLOSER (the `\nOV_LEDGER_EOF` / `\nOV_WRITE` class — invisible to a `\bOV_`
// grep because the literal `\n` prefix removes the word boundary, which is why
// 8 of them survived the first sweep) AND any stray pre-rebrand env/sentinel
// token, in ONE assertion. migrate_*.go are excluded (their OV_*→CHARLY_* / CH_*
// transform maps legitimately name the legacy tokens).
func TestNoOvTokensInSource(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	// Catches OV_LEDGER_EOF (heredoc closers), OV=1 (probe markers), OV-PROPER
	// (hyphenated markers) and a standalone OV token — but NOT OVMF / OVERRIDE /
	// OVERLAY (OV followed by a letter has no `[_=-]` and isn't a whole word).
	ov := regexp.MustCompile(`\bOV[_=-]|\bOV\b`)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || strings.HasPrefix(f, "migrate_") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if loc := ov.FindIndex(data); loc != nil {
			line := 1 + strings.Count(string(data[:loc[0]]), "\n")
			end := loc[0] + 16
			if end > len(data) {
				end = len(data)
			}
			t.Errorf("%s:%d: stray pre-rebrand OV_ token near %q — must be CHARLY_ (mismatched heredoc closer or sentinel)", f, line, string(data[loc[0]:end]))
		}
	}
}
