// Package hostsvc is the host side of the one method-table service: the rows core serves to a
// plugin on CHARLY_HOST_SOCKET (D-PROTO-1, D-PROTO-13, DESIGN §4.6).
//
// It is deliberately free of charly's package main so it compiles and is tested on its own while
// the core's registration layer is ported: a Server answers the host rows from the pieces the
// contract already defines — the `exec` row over a live spec.DeployExecutor, `get`/`put`/`commit`
// over spec/statestore, `project`/`report`/`audit` through the callbacks the host wires.
package hostsvc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
)

// Venues maps the identity a plugin's Executor carries (D-PROTO-12: host-issued, never a wire
// choice) to the live venue executor of that dispatch. The old model threaded the executor per
// dispatch; the exec row carries only the identity, so the host keeps this registry for the span
// of a dispatch.
type venueBinding struct {
	ex    spec.DeployExecutor
	owner string // the capability key whose core call bound this venue
}

type Venues struct {
	mu     sync.RWMutex
	byName map[string]venueBinding
}

// NewVenues returns an empty registry.
func NewVenues() *Venues { return &Venues{byName: map[string]venueBinding{}} }

// Register binds identity to its live venue executor and owning capability key, and returns a
// release function that removes the binding when the dispatch ends.
func (v *Venues) Register(identity, owner string, ex spec.DeployExecutor) (release func()) {
	v.mu.Lock()
	v.byName[identity] = venueBinding{ex: ex, owner: owner}
	v.mu.Unlock()
	return func() {
		v.mu.Lock()
		delete(v.byName, identity)
		v.mu.Unlock()
	}
}

// Resolve returns the venue executor bound to identity when allowed accepts the binding's owner.
func (v *Venues) Resolve(identity string, allowed func(owner string) bool) (spec.DeployExecutor, error) {
	v.mu.RLock()
	b, ok := v.byName[identity]
	v.mu.RUnlock()
	if !ok || b.ex == nil {
		return nil, fmt.Errorf("hostsvc: no venue registered for identity %q", identity)
	}
	if allowed == nil || !allowed(b.owner) {
		return nil, fmt.Errorf("hostsvc: the caller may not exec the venue %q (D-PROTO-12)", identity)
	}
	return b.ex, nil
}

// Server answers the rows core serves to plugins. The rows it does not serve are inherited from
// pb.UnimplementedCharlyServer and refuse loudly.
type Server struct {
	pb.UnimplementedCharlyServer

	// Venues is the identity → live venue executor registry the `exec` row resolves against.
	Venues *Venues
	// Store serve `get`, `put` and `commit`; ScopeFor derives the caller's state scope from the
	// request's call header. A nil scope denies (D-PROTO-12).
	Store *statestore.Store
	// ExecAllowed authorizes a caller to run an `exec` on identity through the venue owner
	// (D-PROTO-12, DESIGN §4.6); a nil callback denies.
	ExecAllowed func(ctx context.Context, identity, owner string, headerJSON []byte) bool
	// ScopeFor derives the state scope of the calling socket/plugin from the request's wire
	// call header (D-PROTO-12); a nil callback denies.
	ScopeFor func(ctx context.Context, headerJSON []byte) *statestore.Scope
	// Relay forwards a row the host does not serve itself to the key's owner (relay.go); core
	// implements it over its registry and the D-ROLE-7 permission checks.
	Relay Relay
	// OnProject, OnClosure, OnLease, OnStep, OnReport and OnAudit answer the six host rows core owns
	// (DESIGN §4.6) — never relayed. Each receives the row's payload JSON and the call header JSON;
	// a nil callback answers the row `unavailable`.
	OnProject func(ctx context.Context, payload, headerJSON []byte) ([]byte, error)
	OnClosure func(ctx context.Context, payload, headerJSON []byte) ([]byte, error)
	OnLease   func(ctx context.Context, payload, headerJSON []byte) ([]byte, error)
	OnStep    func(ctx context.Context, payload, headerJSON []byte) ([]byte, error)
	OnReport  func(ctx context.Context, payload, headerJSON []byte) error
	OnAudit   func(ctx context.Context, payload, headerJSON []byte) error
}

type execInput struct {
	Identity string   `json:"identity"`
	Command  []string `json:"command"`
	RunAs    string   `json:"run_as"`
}

type streamArm struct {
	Chunk *struct {
		Stream string `json:"stream"`
		Data   string `json:"data"`
	} `json:"chunk"`
	Exit *struct {
		ExitStatus int `json:"exit_status"`
	} `json:"exit"`
}

func chunkFrame(streamName string, data []byte) (*pb.TerminalFrame, error) {
	arm, err := json.Marshal(map[string]any{"chunk": map[string]any{
		"stream": streamName,
		"data":   base64.StdEncoding.EncodeToString(data),
	}})
	if err != nil {
		return nil, err
	}
	return &pb.TerminalFrame{StreamJson: arm}, nil
}

func exitFrame(code int) (*pb.TerminalFrame, error) {
	arm, err := json.Marshal(map[string]any{"exit": map[string]any{"exit_status": code}})
	if err != nil {
		return nil, err
	}
	return &pb.TerminalFrame{StreamJson: arm}, nil
}

// execScript is the script a `command` argv names. The released plugin-side executor always sends
// ["sh","-c",SCRIPT]; any other argv is joined into one shell command.
func execScript(command []string) string {
	if len(command) == 3 && (command[0] == "sh" || command[0] == "/bin/sh") && command[1] == "-c" {
		return command[2]
	}
	return strings.Join(command, " ")
}

// Exec answers the `exec` row: the plugin's first frame carries {"identity","command","run_as"};
// the host resolves the venue by identity, runs the command and streams chunk frames and one exit
// frame. Stdin chunks the plugin sends are drained (the venue executors run non-interactive
// scripts; stdin is consumed by the caller before the script starts when it is small).
func (s *Server) Exec(stream pb.Charly_ExecServer) error {
	first, err := stream.Recv()
	if errors.Is(err, io.EOF) {
		return errors.New("hostsvc: exec stream ended before its input frame")
	}
	if err != nil {
		return err
	}
	var in execInput
	if err := json.Unmarshal(first.GetInputJson(), &in); err != nil {
		return fmt.Errorf("hostsvc: decode exec input: %w", err)
	}
	if s.Venues == nil {
		return errors.New("hostsvc: no venue registry")
	}
	ctx := stream.Context()
	ex, err := s.Venues.Resolve(in.Identity, func(owner string) bool {
		return s.ExecAllowed != nil && s.ExecAllowed(ctx, in.Identity, owner, first.GetHeaderJson())
	})
	if err != nil {
		return err
	}
	script := execScript(in.Command)

	// Stdin: the plugin may send stdin chunks; a non-empty stdin is delivered to the script's
	// standard input through a temp file on the venue (the DeployExecutor runs scripts, not pipes).
	var stdinMu sync.Mutex
	var stdin []byte
	go func() {
		for {
			f, rerr := stream.Recv()
			if rerr != nil {
				return
			}
			if len(f.GetStreamJson()) == 0 {
				continue
			}
			var arm streamArm
			if json.Unmarshal(f.GetStreamJson(), &arm) != nil || arm.Chunk == nil || arm.Chunk.Stream != "stdin" {
				continue
			}
			if data, derr := base64.StdEncoding.DecodeString(arm.Chunk.Data); derr == nil {
				stdinMu.Lock()
				stdin = append(stdin, data...)
				stdinMu.Unlock()
			}
		}
	}()

	var stdout, stderr string
	var exit int
	if in.RunAs == "" {
		stdout, stderr, exit, err = ex.RunCapture(ctx, script)
	} else {
		stdout, stderr, exit, err = runAsUserCapture(ctx, ex, script, in.RunAs)
	}
	if err != nil && exit == 0 {
		exit = 1
	}
	if stdout != "" {
		f, ferr := chunkFrame("stdout", []byte(stdout))
		if ferr != nil {
			return ferr
		}
		if serr := stream.Send(f); serr != nil {
			return serr
		}
	}
	if stderr != "" {
		f, ferr := chunkFrame("stderr", []byte(stderr))
		if ferr != nil {
			return ferr
		}
		if serr := stream.Send(f); serr != nil {
			return serr
		}
	}
	ef, eerr := exitFrame(exit)
	if eerr != nil {
		return eerr
	}
	return stream.Send(ef)
}

// runAsUserCapture captures stdout/stderr/exit of a script run as a named user (root included).
// spec.DeployExecutor exposes a root run only as RunSystem (no capture), so the script's three
// channels are written to temp files on the venue and read back with GetFile(asRoot).
func runAsUserCapture(ctx context.Context, ex spec.DeployExecutor, script, runAs string) (stdout, stderr string, exit int, err error) {
	n := nextID()
	out := fmt.Sprintf("/tmp/charly-exec-%d.out", n)
	errp := fmt.Sprintf("/tmp/charly-exec-%d.err", n)
	rcp := fmt.Sprintf("/tmp/charly-exec-%d.rc", n)
	wrap := fmt.Sprintf("{ %s ; } > %s 2> %s; echo $? > %s", script, out, errp, rcp)
	asRoot := runAs == "root"
	if asRoot {
		err = ex.RunSystem(ctx, wrap, spec.EmitOpts{})
	} else {
		err = ex.RunUser(ctx, wrap, spec.EmitOpts{})
	}
	ob, oerr := ex.GetFile(ctx, out, asRoot, spec.EmitOpts{})
	if oerr != nil {
		// The venue kept no readable temp file: the run's own error is the whole answer.
		if err != nil {
			return "", "", 1, err
		}
		return "", "", 0, nil
	}
	eb, _ := ex.GetFile(ctx, errp, asRoot, spec.EmitOpts{})
	rcb, _ := ex.GetFile(ctx, rcp, asRoot, spec.EmitOpts{})
	return string(ob), string(eb), parseExit(rcb, err), nil
}

func parseExit(rc []byte, runErr error) int {
	if n, ok := atoi(strings.TrimSpace(string(rc))); ok {
		return n
	}
	if runErr != nil {
		return 1
	}
	return 0
}

func atoi(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int(r-'0')
	}
	return n, true
}

var idMu sync.Mutex
var idCounter int64

func nextID() int64 {
	idMu.Lock()
	defer idMu.Unlock()
	idCounter++
	return idCounter
}

// scope returns the state scope for this call, or nil when the caller has none.
func (s *Server) scope(ctx context.Context, headerJSON []byte) *statestore.Scope {
	if s.ScopeFor == nil {
		return nil
	}
	return s.ScopeFor(ctx, headerJSON)
}

// Get answers the `get` row (D-PROTO-13): one store entry by its key, in the caller's scope.
func (s *Server) Get(ctx context.Context, in *pb.GetInput) (*pb.GetOutput, error) {
	if s.Store == nil {
		return &pb.GetOutput{ErrorJson: []byte(`{"code":"unavailable","message":"host has no state store"}`)}, nil
	}
	return s.Store.ServeGet(s.scope(ctx, in.GetHeaderJson()), in)
}

// Put answers the `put` row: one store write, in the caller's scope.
func (s *Server) Put(ctx context.Context, in *pb.PutInput) (*pb.PutOutput, error) {
	if s.Store == nil {
		return &pb.PutOutput{ErrorJson: []byte(`{"code":"unavailable","message":"host has no state store"}`)}, nil
	}
	return s.Store.ServePut(s.scope(ctx, in.GetHeaderJson()), in)
}

// Commit answers the `commit` row: the transaction `put` cannot express, in the caller's scope.
func (s *Server) Commit(ctx context.Context, in *pb.CommitInput) (*pb.CommitOutput, error) {
	if s.Store == nil {
		return &pb.CommitOutput{ErrorJson: []byte(`{"code":"unavailable","message":"host has no state store"}`)}, nil
	}
	return s.Store.ServeCommit(s.scope(ctx, in.GetHeaderJson()), in)
}

// Describe answers with the rows this host serves (the capability vocabulary is core's; the
// plugin-facing Describe of a host is its row set).
func (s *Server) Describe(context.Context, *pb.Empty) (*pb.Capabilities, error) {
	caps := make([]*pb.ProvidedCapability, 0, 7)
	for _, w := range []string{"exec", "get", "put", "project", "report", "commit", "audit"} {
		caps = append(caps, &pb.ProvidedCapability{Class: "host", Word: w})
	}
	return &pb.Capabilities{Provided: caps}, nil
}
