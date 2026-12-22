package hostsvc

import (
	"context"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"testing"

	specexec "github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
)

// execOnHost runs script on this machine through the `exec` row as runAs.
func execOnHost(t *testing.T, ctx context.Context, script, runAs string) (stdout, stderr string, exit int) {
	t.Helper()
	v := NewVenues()
	v.Register("local.host", "kind:local", specexec.ShellExecutor{})
	s := &Server{Venues: v, ExecAllowed: func(context.Context, string, string, []byte) bool { return true }}
	st := &fakeExecStream{ctx: ctx, toRecv: []*pb.TerminalFrame{inputFrame(t, "local.host", []string{"sh", "-c", script}, runAs)}}
	if err := s.Exec(st); err != nil {
		t.Fatalf("Exec: %v", err)
	}
	return arms(t, st.sent)
}

// needsUser skips where this session cannot become name without a password.
func needsUser(t *testing.T, name string) {
	t.Helper()
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	if me.Username == name {
		t.Skipf("the session already is %s", name)
	}
	if err := exec.Command("sudo", "-n", "-u", name, "true").Run(); err != nil {
		t.Skipf("sudo -n -u %s is unavailable on this host: %v", name, err)
	}
}

// A command runs as the user its request names, and its output, error output and status come back.
func TestExecRunsAsTheNamedUser(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{me.Username, "root", "nobody"} {
		t.Run(name, func(t *testing.T) {
			if name != me.Username {
				needsUser(t, name)
			}
			out, errs, exit := execOnHost(t, t.Context(), "id -un; echo problem >&2; exit 7", name)
			if strings.TrimSpace(out) != name || strings.TrimSpace(errs) != "problem" || exit != 7 {
				t.Errorf("run_as %s: stdout %q, stderr %q, exit %d", name, out, errs, exit)
			}
		})
	}
	if left, _ := filepath.Glob("/tmp/charly-exec-*"); len(left) != 0 {
		t.Errorf("the commands left files on the venue: %v", left)
	}
}
