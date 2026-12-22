package hostsvc

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	specexec "github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// A command runs with the arguments its request names, on this machine and over ssh, which gets the
// script on the standard input of the far shell.
func TestExecRunsTheArgumentsAsTheyAre(t *testing.T) {
	dir := t.TempDir()
	ssh := "#!/bin/sh\nwhile [ \"$1\" != bash ]; do shift; done\nexec \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(ssh), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	for name, venue := range map[string]spec.DeployExecutor{
		"host": specexec.ShellExecutor{},
		"ssh":  &specexec.SSHExecutor{User: "test", Host: "guest"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, c := range []struct {
				command []string
				want    string
			}{
				{[]string{"sh", "-c", "cat\necho after"}, "after\n"}, // the first line does not read the second
				{[]string{"printf", "[%s]", "a  b", "", "it's $HOME"}, "[a  b][][it's $HOME]"},
			} {
				v := NewVenues()
				v.Register("venue", "kind:any", venue)
				s := &Server{Venues: v, ExecAllowed: func(context.Context, string, string, []byte) bool { return true }}
				st := &fakeExecStream{ctx: t.Context(), toRecv: []*pb.TerminalFrame{inputFrame(t, "venue", c.command, "")}}
				if err := s.Exec(st); err != nil {
					t.Fatal(err)
				}
				if out, errs, exit := arms(t, st.sent); out != c.want || errs != "" || exit != 0 {
					t.Errorf("%q: stdout %q, stderr %q, exit %d; want %q", c.command, out, errs, exit, c.want)
				}
			}
		})
	}
}
