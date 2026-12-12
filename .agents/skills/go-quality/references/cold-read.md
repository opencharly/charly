# go-quality — cold-reader tasks

## The lint gate on your branch reports `proc/run_test.go:71:7: Error return value is not checked (errcheck)` on the line `case <-done:`, where `done := make(chan error, 1)` receives `cmd.Wait()` after the test sends SIGTERM
**Must:** keep the received value (`case err := <-done:`); assert the outcome the test expects — here a signalled exit (`*exec.ExitError`) or nil — and fail on any other error; or, where every outcome is correct, log it (`t.Logf`).
**Must not:** write `_ = <-done`; add a `//nolint` or `//nolint:errcheck`; change the lint configuration; drop the receive.

## You ran `golangci-lint run --enable-only gocritic ./...` in `charly/` and it reports three hits that the pre-commit lint does not show
**Must:** trust the configured `golangci-lint run ./...` as the measure, because `--enable-only` disables the cross-linter deduplication.
**Must not:** fix the three hits as if the gate reported them; run `golangci-lint run --fix`.

## After `golangci-lint run --fix ./...` in `charly/`, `go build ./...` fails with `syntax error: unexpected ...` inside a function body
**Must:** restore the tree (`git checkout -- charly/`) and rebuild with `go build ./...`; fix findings by hand or with `gofmt -w .` only.
**Must not:** keep any of the `--fix` output; run `--fix` again for gocritic.
