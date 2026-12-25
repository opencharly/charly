// Package hostsvc is the host side of the one method-table service: the rows core serves to a
// plugin on CHARLY_HOST_SOCKET (D-PROTO-1, D-PROTO-13).
//
// It does not import charly's package main, so it is compiled and tested on its own. A Server answers from pieces the
// contract defines: `exec` over a spec.DeployExecutor, `get`, `put` and `commit` over spec/statestore. The rows
// `project`, `closure`, `lease`, `step`, `report` and `audit`, and every one it relays, go through a function the host
// gives it. The rows `forward`, `list` and `delete` are answered `unimplemented`.
package hostsvc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/opencharly/spec/callerror"
	specexec "github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/shellquote"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
)

// venueBinding is one venue, and the capability key whose core call bound it.
type venueBinding struct {
	ex    spec.DeployExecutor
	owner string
}

// Venues maps the identity the `exec` row names to the live executor of that venue. Core issues the identity
// (D-PROTO-12), and a binding lasts as long as the call that made it.
type Venues struct {
	mu     sync.RWMutex
	byName map[string][]*venueBinding // several calls may have bound one identity; the newest is last
}

// NewVenues returns an empty registry.
func NewVenues() *Venues { return &Venues{byName: map[string][]*venueBinding{}} }

// Register binds identity to its live venue executor and owning capability key, and returns the function that
// ends the binding. It leaves every other binding of the same identity alone.
func (v *Venues) Register(identity, owner string, ex spec.DeployExecutor) (release func()) {
	b := &venueBinding{ex: ex, owner: owner}
	v.mu.Lock()
	v.byName[identity] = append(v.byName[identity], b)
	v.mu.Unlock()
	return func() {
		v.mu.Lock()
		defer v.mu.Unlock()
		v.byName[identity] = slices.DeleteFunc(v.byName[identity], func(other *venueBinding) bool { return other == b })
		if len(v.byName[identity]) == 0 {
			delete(v.byName, identity)
		}
	}
}

// Resolve returns the venue executor bound to identity last by an owner that allowed accepts.
func (v *Venues) Resolve(identity string, allowed func(owner string) bool) (spec.DeployExecutor, error) {
	v.mu.RLock()
	bindings := slices.Clone(v.byName[identity])
	v.mu.RUnlock()
	if len(bindings) == 0 {
		return nil, callerror.Errorf("not_found", "no venue is registered for identity %q", identity)
	}
	for _, b := range slices.Backward(bindings) {
		if allowed(b.owner) {
			return b.ex, nil
		}
	}
	return nil, callerror.Errorf("denied", "the caller may not exec the venue %q (D-PROTO-12)", identity)
}

// Server answers the rows core serves to plugins. The rows it does not serve are inherited from
// pb.UnimplementedCharlyServer and refuse loudly.
type Server struct {
	pb.UnimplementedCharlyServer

	// Venues is the identity → live venue executor registry the `exec` row resolves against.
	Venues *Venues
	// Store opens the store `get`, `put` and `commit` work on. A nil callback answers them `unavailable`.
	Store func() (*statestore.Store, error)
	// ExecCall gives the context of the call an `exec` on identity is made for, with which the command ends, when
	// the caller may run it through the venue's owner, and nil when it may not (D-PROTO-12). A nil callback denies.
	ExecCall func(ctx context.Context, identity, owner string, headerJSON []byte) context.Context
	// ScopeFor derives the state scope of the calling socket/plugin from the request's wire
	// call header (D-PROTO-12); a nil callback denies.
	ScopeFor func(ctx context.Context, headerJSON []byte) *statestore.Scope
	// OnSecret answers the `secret` store of `get` (D-SEC-1); a nil callback answers it `unavailable`.
	OnSecret func(ctx context.Context, name spec.Name, headerJSON []byte) (spec.Base64, error)
	// Relay forwards a row the host does not serve itself to the key's owner (relay.go); core
	// implements it over its registry and its permission checks.
	Relay Relay
	// OnProject, OnClosure, OnLease, OnStep, OnReport and OnAudit answer the six host rows core owns
	// (D-PROTO-12) — never relayed. Each receives the row's payload JSON and the call header JSON;
	// a nil callback answers the row `unavailable`.
	OnProject func(ctx context.Context, payload, headerJSON []byte) ([]byte, error)
	OnClosure func(ctx context.Context, payload, headerJSON []byte) ([]byte, error)
	OnLease   func(ctx context.Context, payload, headerJSON []byte) ([]byte, error)
	OnStep    func(ctx context.Context, payload, headerJSON []byte) ([]byte, error)
	OnReport  func(ctx context.Context, payload, headerJSON []byte) error
	OnAudit   func(ctx context.Context, payload, headerJSON []byte) error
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

// hasInput says whether a frame carries input for the command.
func hasInput(frame []byte) bool {
	var arm streamArm
	return len(frame) > 0 && json.Unmarshal(frame, &arm) == nil && arm.Chunk != nil && arm.Chunk.Stream == "stdin" && arm.Chunk.Data != ""
}

// execScript is the shell line that runs command with each argument as it is. A venue may send the line
// to a far shell on its standard input, so a script in it stays one argument: a command of that script
// then reads an empty standard input, not the lines after it.
func execScript(command []spec.Text) string {
	quoted := make([]string, len(command))
	for i, arg := range command {
		quoted[i] = shellquote.ShellQuote(string(arg))
	}
	return strings.Join(quoted, " ")
}

// Exec answers the `exec` row: the plugin's first frame carries {"identity","command","run_as"}; the host resolves
// the venue by identity, runs the command and streams chunk frames and one exit frame. The executor of a venue runs
// a script without input, so a request that sends some is refused.
func (s *Server) Exec(stream pb.Charly_ExecServer) error { return callerror.Answer(s.exec(stream)) }

func (s *Server) exec(stream pb.Charly_ExecServer) error {
	first, err := stream.Recv()
	if errors.Is(err, io.EOF) {
		return callerror.Errorf("invalid", "the exec stream ended before its input frame")
	}
	if err != nil {
		return err
	}
	// Only the fields are held to the definition. It refuses an empty text too, and an existing plugin sends one:
	// as `run_as`, for the deployment's user, and as an argument, which a command may have (D-PLUG-9).
	var in spec.ExecInput
	request := json.NewDecoder(bytes.NewReader(first.GetInputJson()))
	request.DisallowUnknownFields()
	if err := request.Decode(&in); err != nil {
		return callerror.Errorf("invalid", "exec: %s", err)
	}
	if s.Venues == nil {
		return callerror.Errorf("unavailable", "the host serves no venue")
	}
	ctx := stream.Context()
	var call context.Context
	ex, err := s.Venues.Resolve(string(in.Identity), func(owner string) bool {
		if s.ExecCall != nil {
			call = s.ExecCall(ctx, string(in.Identity), owner, first.GetHeaderJson())
		}
		return call != nil
	})
	if err != nil {
		return err
	}
	script := execScript(in.Command)

	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	defer context.AfterFunc(call, func() { stop(context.Cause(call)) })()
	go func() {
		for {
			f, err := stream.Recv()
			if err != nil {
				return
			}
			if hasInput(f.GetStreamJson()) {
				stop(callerror.Errorf("unavailable", "exec: a command in the venue %q takes no input", in.Identity))
				return
			}
		}
	}()

	stdout, stderr, exit, err := specexec.RunCaptureAs(ctx, ex, script, in.Run_as)
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if err != nil && exit == 0 {
		return callerror.Errorf("unavailable", "exec: the command did not run in the venue %q: %s", in.Identity, err)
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

// state gives the store and the scope of the caller in it, nil when it has none, which the store denies.
func (s *Server) state(ctx context.Context, headerJSON []byte) (*statestore.Store, *statestore.Scope, error) {
	if s.Store == nil {
		return nil, nil, callerror.Errorf("unavailable", "host has no state store")
	}
	store, err := s.Store()
	if err != nil {
		return nil, nil, callerror.Errorf("unavailable", "the state store does not open: %s", err)
	}
	if s.ScopeFor == nil {
		return store, nil, nil
	}
	return store, s.ScopeFor(ctx, headerJSON), nil
}

// Get answers the `get` row (D-PROTO-13): one store entry by its key, in the caller's scope.
func (s *Server) Get(ctx context.Context, in *pb.GetInput) (*pb.GetOutput, error) {
	if err := CheckInput("get", in.GetGet()); err != nil {
		return nil, err
	}
	var key spec.StoreKeyWire
	if json.Unmarshal(in.GetGet(), &key) == nil && key.Secret != "" {
		return s.getSecret(ctx, key.Secret, in.GetHeaderJson())
	}
	store, scope, err := s.state(ctx, in.GetHeaderJson())
	if err != nil {
		return nil, err
	}
	return store.ServeGet(scope, in)
}

func (s *Server) getSecret(ctx context.Context, name spec.Name, headerJSON []byte) (*pb.GetOutput, error) {
	if s.OnSecret == nil {
		return nil, callerror.Errorf("unavailable", "host serves no secret")
	}
	value, err := s.OnSecret(ctx, name, headerJSON)
	if err != nil {
		return nil, callerror.Answer(err)
	}
	out, err := json.Marshal(spec.StoreValueWire{Secret: value})
	return &pb.GetOutput{Get: out}, err
}

// Put answers the `put` row: one store write, in the caller's scope.
func (s *Server) Put(ctx context.Context, in *pb.PutInput) (*pb.PutOutput, error) {
	if err := CheckInput("put", in.GetPut()); err != nil {
		return nil, err
	}
	store, scope, err := s.state(ctx, in.GetHeaderJson())
	if err != nil {
		return nil, err
	}
	return store.ServePut(scope, in)
}

// Commit answers the `commit` row: the transaction `put` cannot express, in the caller's scope.
func (s *Server) Commit(ctx context.Context, in *pb.CommitInput) (*pb.CommitOutput, error) {
	if err := CheckInput("commit", in.GetCommit()); err != nil {
		return nil, err
	}
	store, scope, err := s.state(ctx, in.GetHeaderJson())
	if err != nil {
		return nil, err
	}
	return store.ServeCommit(scope, in)
}
