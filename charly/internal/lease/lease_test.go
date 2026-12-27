package lease

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// A live process of this boot is alive only when its id and start time both match (D-HW-14).
func TestSelfIsAnAliveProcessOfThisBoot(t *testing.T) {
	self, err := Self()
	if err != nil {
		t.Fatalf("Self: %v", err)
	}
	if self.Id != int64(os.Getpid()) {
		t.Fatalf("Self id = %d, want %d", self.Id, os.Getpid())
	}
	if self.Started == "" || self.Boot == "" {
		t.Fatalf("Self = %+v, want a start time and a boot", self)
	}
	dead, err := Dead(self)
	if err != nil {
		t.Fatalf("Dead(Self): %v", err)
	}
	if dead {
		t.Fatalf("Dead(Self) = true, want false: %+v", self)
	}
}

// The test of D-HW-14: dead when the boot differs, when the start time differs, or when no such
// process exists in this boot; neither when the identity is no process at all.
func TestDeadReadsTheBootTheStartTimeAndTheProcessTable(t *testing.T) {
	self, err := Self()
	if err != nil {
		t.Fatalf("Self: %v", err)
	}
	otherBoot := spec.LeaseProcess{Id: self.Id, Started: self.Started, Boot: "00000000-0000-0000-0000-000000000000"}
	if dead, err := Dead(otherBoot); err != nil || !dead {
		t.Fatalf("Dead(other boot) = %v, %v; want true, nil", dead, err)
	}
	otherStart := spec.LeaseProcess{Id: self.Id, Started: "1", Boot: self.Boot}
	if dead, err := Dead(otherStart); err != nil || !dead {
		t.Fatalf("Dead(other start time, same id and boot) = %v, %v; want true, nil", dead, err)
	}
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatalf("run true: %v", err)
	}
	gone := spec.LeaseProcess{Id: int64(cmd.Process.Pid), Started: "1", Boot: self.Boot}
	if dead, err := Dead(gone); err != nil || !dead {
		t.Fatalf("Dead(ended process) = %v, %v; want true, nil", dead, err)
	}
	unidentified := spec.LeaseProcess{}
	if _, err := Dead(unidentified); err == nil {
		t.Fatal("Dead(unidentified) = nil error, want doubt")
	}
}

func TestStartTimeIsThe22ndFieldOfStat(t *testing.T) {
	started, err := startTime(os.Getpid())
	if err != nil {
		t.Fatalf("startTime: %v", err)
	}
	if started == "" || strings.ContainsAny(started, " \t\n") {
		t.Fatalf("startTime = %q, want one field", started)
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(os.Getpid()) + "/stat")
	if err != nil {
		t.Fatalf("read stat: %v", err)
	}
	s := string(b)
	fields := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
	if got, want := started, fields[19]; got != want {
		t.Fatalf("startTime = %q, want field 22 %q", got, want)
	}
}
