// Package lease holds core's lease records, their locks, and the claim, end, recovery and named end
// of a lease (D-HW-4, D-HW-8, D-HW-12 to D-HW-14). A lease is one durable record per leased host
// resource of a claim, written in the state root (D-DEP-5) beside one lease lock per resource. Core
// writes a record before any ownership change and advances it after each; a record counts as a
// lease on its resource, for the conflict check of D-HW-8, until it is dropped (D-HW-12).
//
// A lease lasts while its claimant is running: it ends when the claimant stops or its claim is
// refused (Store.End, Claiming.Refused), when recovery finds its process dead (Store.Recover), or
// when an operator names it (Store.Resume, D-HW-14). The claim and its normal end are called by
// core's stage driver, which holds the claimant's deployment lock for the whole claim (D-DEP-4,
// D-HW-12).
//
// The package names no driver mode and holds no GPU code (D-HW-14). Everything it needs to know
// about a deployment a record or a holder field names — its state, whether it is preemptible, its
// resume policy, the resources its own needs name, and the transition that stops or resumes it
// through its kind under the holder's deployment lock — it asks of a World (D-HW-13).
package lease

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/opencharly/spec/spec"
)

// Progress words of a record (D-HW-12).
const (
	Planned = "planned" // no holder has been stopped yet
	Cleared = "cleared" // the listed holders are stopped, the claim is not yet granted
	Held    = "held"
	Ending  = "ending"
)

// Outcome words an ending record carries when the process that ends it knows it (D-HW-13).
const (
	Success = "success"
	Failure = "failure"
)

// Mode words a lease is asked and recorded at (D-HW-8).
const (
	Shared    = "shared"
	Exclusive = "exclusive"
)

// State is a deployment's state as its kind reports it. Any state other than Running or Stopped is
// "any other state" to D-HW-14: the holder is left as it is.
type State string

const (
	Running State = "running"
	Stopped State = "stopped"
)

// Resume is a holder's own resume policy (D-HW-13).
type Resume string

const (
	ResumeAlways    Resume = "always"     // after any end
	ResumeOnSuccess Resume = "on_success" // only when the record's outcome is success
)

// Node is what the lease package asks about a deployment a record's claimant or a holder field
// names (D-HW-4, D-HW-13).
type Node struct {
	Preemptible bool   // D-HW-4: a non-preemptible claim may stop it
	Resume      Resume // D-HW-13: when the claim that stopped it resumes it
}

// Need is a resource a deployment's own needs name, with the mode the need asks (D-HW-8).
type Need struct {
	Resource spec.Name
	Mode     string // Shared or Exclusive
}

// World is what the lease package asks of the rest of core about the deployments records and
// holder fields name. A process that stops or resumes a holder does so through its kind's
// transition, under the holder's deployment lock (D-HW-12, D-HW-13); the package names no driver
// mode (D-HW-14). Tests pass a fake.
type World interface {
	// State reports the state of the deployment ref names: Running, Stopped, or any other state.
	State(ctx context.Context, ref spec.Ref) (State, error)
	// Node reports whether the deployment is preemptible and its resume policy.
	Node(ctx context.Context, ref spec.Ref) (Node, error)
	// Needs reports the resources the deployment's own needs name, with the mode each asks.
	Needs(ctx context.Context, ref spec.Ref) ([]Need, error)
	// Transition stops the deployment (to Stopped) or starts it (to Running) through its kind,
	// under the holder's deployment lock (D-HW-12, D-HW-13).
	Transition(ctx context.Context, ref spec.Ref, to State) error
}

// Self returns the identity of this process: its id, its start time and the boot it started in,
// the three facts D-HW-12 records and D-HW-14's test of a dead process reads.
func Self() (spec.LeaseProcess, error) {
	boot, err := bootID()
	if err != nil {
		return spec.LeaseProcess{}, err
	}
	started, err := startTime(os.Getpid())
	if err != nil {
		return spec.LeaseProcess{}, err
	}
	return spec.LeaseProcess{Id: int64(os.Getpid()), Started: spec.Text(started), Boot: spec.Text(boot)}, nil
}

// Dead reports whether the process p names is dead (true) or alive (false). A process is dead
// only when its id and start time match no live process of the boot it started in, or the boot
// differs, and alive only when they match a live process of that boot; any other doubt, including
// an unreadable process table, is neither and returns an error (D-HW-14).
func Dead(p spec.LeaseProcess) (bool, error) {
	if p.Id <= 0 || p.Started == "" || p.Boot == "" {
		return false, fmt.Errorf("the process %d (started %q, boot %q) is not identified", p.Id, p.Started, p.Boot)
	}
	boot, err := bootID()
	if err != nil {
		return false, err
	}
	if string(p.Boot) != boot {
		return true, nil
	}
	started, err := startTime(int(p.Id))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return true, nil // no such process in this boot
		}
		return false, err // an unreadable process table is neither dead nor alive
	}
	return started != string(p.Started), nil
}

func bootID() (string, error) {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", fmt.Errorf("the boot id: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

// startTime is the start time of pid: field 22 of /proc/<pid>/stat, after the command name, which
// may hold spaces and parentheses.
func startTime(pid int) (string, error) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", err
	}
	s := string(b)
	after := strings.LastIndexByte(s, ')')
	if after < 0 {
		return "", fmt.Errorf("/proc/%d/stat: no command name", pid)
	}
	f := strings.Fields(s[after+1:])
	if len(f) < 20 {
		return "", fmt.Errorf("/proc/%d/stat: %d fields after the command name, want at least 20", pid, len(f))
	}
	return f[19], nil
}
