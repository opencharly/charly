// Package hostsvc is the host side of the one method-table service: the rows core serves to a
// plugin on CHARLY_HOST_SOCKET (D-PROTO-1, D-PROTO-13).
//
// It is deliberately free of charly's package main so it compiles and is tested on its own while
// the core's registration layer is ported: a Server answers the host rows from the pieces the
// contract already defines — the `exec` row over a live spec.DeployExecutor, `get`/`put`/`commit`
// over spec/statestore, `project`/`report`/`audit` through the callbacks the host wires.
package hostsvc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"

	"github.com/opencharly/spec/callerror"
	specexec "github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/shellquote"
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
		return nil, callerror.Errorf("not_found", "no venue is registered for identity %q", identity)
	}
	if allowed == nil || !allowed(b.owner) {
		return nil, callerror.Errorf("denied", "the caller may not exec the venue %q (D-PROTO-12)", identity)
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
	// (D-PROTO-12); a nil callback denies.
	ExecAllowed func(ctx context.Context, identity, owner string, headerJSON []byte) bool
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

// Exec answers the `exec` row: the plugin's first frame carries {"identity","command","run_as"};
// the host resolves the venue by identity, runs the command and streams chunk frames and one exit
// frame. Stdin chunks the plugin sends are drained (the venue executors run non-interactive
// scripts; stdin is consumed by the caller before the script starts when it is small).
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
	ex, err := s.Venues.Resolve(string(in.Identity), func(owner string) bool {
		return s.ExecAllowed != nil && s.ExecAllowed(ctx, string(in.Identity), owner, first.GetHeaderJson())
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

	stdout, stderr, exit, err := specexec.RunCaptureAs(ctx, ex, script, in.Run_as)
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

// scope returns the state scope for this call, or nil when the caller has none.
func (s *Server) scope(ctx context.Context, headerJSON []byte) *statestore.Scope {
	if s.ScopeFor == nil {
		return nil
	}
	return s.ScopeFor(ctx, headerJSON)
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
	if s.Store == nil {
		return nil, callerror.Errorf("unavailable", "host has no state store")
	}
	return s.Store.ServeGet(s.scope(ctx, in.GetHeaderJson()), in)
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
	if s.Store == nil {
		return nil, callerror.Errorf("unavailable", "host has no state store")
	}
	return s.Store.ServePut(s.scope(ctx, in.GetHeaderJson()), in)
}

// Commit answers the `commit` row: the transaction `put` cannot express, in the caller's scope.
func (s *Server) Commit(ctx context.Context, in *pb.CommitInput) (*pb.CommitOutput, error) {
	if err := CheckInput("commit", in.GetCommit()); err != nil {
		return nil, err
	}
	if s.Store == nil {
		return nil, callerror.Errorf("unavailable", "host has no state store")
	}
	return s.Store.ServeCommit(s.scope(ctx, in.GetHeaderJson()), in)
}
