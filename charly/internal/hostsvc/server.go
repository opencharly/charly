// Package hostsvc is the host side of the one method-table service: the rows core serves to a
// plugin on CHARLY_HOST_SOCKET (D-PROTO-1, D-PROTO-13).
//
// It does not import charly's package main, so it is compiled and tested on its own. A Server answers from pieces the
// contract defines: `exec` over a spec.DeployExecutor, `get`, `put` and `commit` over spec/statestore. The rows
// `project`, `closure`, `step` and `report`, and every one it relays, go through a function the host gives it. The row
// `forward` is answered `unimplemented`.
package hostsvc

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/climodel"
	specexec "github.com/opencharly/spec/exec"
	"github.com/opencharly/spec/proc"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/shellquote"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
)

// Server answers the rows core serves to plugins. The rows it does not serve are inherited from
// pb.UnimplementedCharlyServer and refuse loudly.
type Server struct {
	pb.UnimplementedCharlyServer

	// Store opens the store `get`, `put` and `commit` work on. A nil callback answers them `unavailable`.
	Store func() (*statestore.Store, error)
	// OnVenue gives the context of the call that an `exec` on identity is made for, with which the command ends, and the
	// venue it runs in, which is the one of the call when the request names none (D-VENUE-5). An error says that there is
	// no such venue. A nil callback answers it `unavailable`.
	OnVenue func(ctx context.Context, identity spec.Ref, headerJSON []byte) (context.Context, spec.DeployExecutor, error)
	// ScopeFor derives the state scope of a request for row from its call header (D-PROTO-12). identity is the
	// deployment whose state it names, if any. An error refuses the request (D-ROLE-7).
	ScopeFor func(ctx context.Context, row string, identity spec.Ref, headerJSON []byte) (*statestore.Scope, error)
	// OnSecret answers the `secret` store of `get` (D-SEC-1); a nil callback answers it `unavailable`.
	OnSecret func(ctx context.Context, name spec.Name, headerJSON []byte) (spec.Base64, error)
	// OnPutSecret answers the `secret` store of `put` (D-SEC-4); a nil callback answers it `unavailable`.
	OnPutSecret func(ctx context.Context, name spec.Name, value spec.Base64, headerJSON []byte) (spec.Digest, error)
	// OnListSecret and OnDeleteSecret answer the `secret` store of `list` and `delete` (D-PROTO-20); a nil callback
	// answers it `unavailable`.
	OnListSecret   func(ctx context.Context, headerJSON []byte) ([]spec.Name, error)
	OnDeleteSecret func(ctx context.Context, name spec.Name, headerJSON []byte) error
	// OnConfig gives the section of the local document that is the caller's own (D-STORE-2); a nil callback gives none.
	OnConfig func(ctx context.Context, headerJSON []byte) (spec.Opaque, error)
	// OnRun answers `run`: a plugin starts a command (D-PROTO-25). A nil callback answers it `unavailable`.
	OnRun func(ctx context.Context, key string, payload, headerJSON []byte, term *Terminal) error
	// OnCommand, OnDocument, OnNode and OnRelease answer the `command`, `document`, `node` and `release` stores of `get`
	// (D-PROTO-25, D-PROTO-17, D-PROTO-21, D-PROTO-18); without them Store refuses the row by its name.
	OnCommand  func(ctx context.Context, headerJSON []byte) ([]spec.CommandReport, error)
	OnDocument func(ctx context.Context, headerJSON []byte) ([]spec.DocumentReport, error)
	OnNode     func(ctx context.Context, key spec.NodeKey, headerJSON []byte) (spec.NodeSet, error)
	OnRelease  func(ctx context.Context, repo spec.Repo, headerJSON []byte) (spec.Release, error)
	// OnHostPath answers the `host_path` store of `get` (D-PROTO-24).
	OnHostPath func(ctx context.Context, path spec.HostPath, headerJSON []byte) (spec.Directory, error)
	// OnPublication answers the `publication` store of `get` (D-PUB-4).
	OnPublication func(ctx context.Context, identity spec.Ref, headerJSON []byte) (spec.PublicationSet, error)
	// OnGetLocalDocument and OnPutLocalDocument answer the `local_document` store (D-PROTO-19).
	OnGetLocalDocument func(ctx context.Context, headerJSON []byte) (spec.LocalDocument, error)
	OnPutLocalDocument func(ctx context.Context, doc spec.LocalDocument, headerJSON []byte) (spec.Digest, error)
	// OnArtifact and OnPutArtifact answer the `artifact` store (D-PROTO-28, D-PROTO-29).
	OnArtifact    func(ctx context.Context, digest spec.Digest, headerJSON []byte) (spec.Directory, error)
	OnPutArtifact func(ctx context.Context, dir spec.Directory, headerJSON []byte) (spec.Digest, error)
	// OnPluginPackage answers the `plugin_package` store of `get` (D-PROTO-23).
	OnPluginPackage func(ctx context.Context, headerJSON []byte) (spec.PluginPackageSet, error)
	// Relay answers a row a plugin sent for the key of another one (relay.go).
	Relay Relay
	// OnProject, OnClosure, OnStep and OnReport answer the four host rows core owns
	// (D-PROTO-12) — never relayed. Each receives the row's payload JSON and the call header JSON;
	// a nil callback answers the row `unavailable`.
	OnProject func(ctx context.Context, payload, headerJSON []byte) ([]byte, error)
	OnClosure func(ctx context.Context, payload, headerJSON []byte) ([]byte, error)
	OnStep    func(ctx context.Context, payload, headerJSON []byte) ([]byte, error)
	OnReport  func(ctx context.Context, payload, headerJSON []byte) error
	// OnLog answers the `log` row a plugin sends for the driver of a node (D-ROLE-7, D-PROTO-10) — never relayed. It
	// receives the key the call header names, the caller's #LogRequest and the call header; each #Stream arm goes to
	// send and the answer is the row's output, which the stream's last frame carries alone (D-PROTO-1). A nil
	// callback answers the row `unavailable`.
	OnLog func(ctx context.Context, key string, payload, headerJSON []byte, send func(arm []byte) error) ([]byte, error)
	// OnCopy and OnConsole answer the `copy` and `console` rows a plugin sends for the driver of a deployment (D-ROLE-7,
	// D-VENUE-1, D-VENUE-6) — never relayed. Each receives the key the call header names, the caller's request, the
	// call header and the plugin's terminal stream; a nil callback answers the row `unavailable`.
	OnCopy    func(ctx context.Context, key string, payload, headerJSON []byte, term *Terminal) error
	OnConsole func(ctx context.Context, key string, payload, headerJSON []byte, term *Terminal) error
	// OnChange answers the rows that change a deployment: `realize`, `transition`, `capture` and `restore` (D-ROLE-7,
	// D-PROTO-1) — never relayed. It receives the row name, the key the call header names, the caller's #CallerRequest
	// and the call header; each #Stream arm of a streaming row goes to send, which is nil for `transition`, and the
	// answer is the row's output. A nil callback answers these rows `unavailable`.
	OnChange Change

	execGrace time.Duration // how long a plugin may take to read the last output of a command that is cut (D-PROTO-8); 0 is the grace of a call
}

// streamFrame is one message of a stream.
func streamFrame(arm map[string]any) *pb.TerminalFrame {
	raw, _ := json.Marshal(arm) // words, numbers and bytes, which JSON always has a form for
	return &pb.TerminalFrame{StreamJson: raw}
}

// output sends the plugin what a command writes when it is written, and how the command ended. The two streams of a
// command are written at the same time, and a call's stream takes one message at a time.
type output struct {
	mu     sync.Mutex
	stream pb.Charly_ExecServer
	stop   context.CancelCauseFunc // ends the call when a message cannot be sent
	late   context.Context         // over at the end of the grace of the call, when no message is waited for any more
}

func (o *output) send(arm map[string]any) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.late.Err() != nil {
		return context.Cause(o.late) // the message before this one may still wait
	}
	sent := make(chan error, 1)
	go func() { sent <- o.stream.Send(streamFrame(arm)) }() // it ends with the call when the plugin reads no more
	select {
	case err := <-sent:
		if err != nil {
			o.stop(err)
		}
		return err
	case <-o.late.Done():
		return context.Cause(o.late)
	}
}

type outputStream struct {
	*output
	name string
}

func (o *output) of(name string) io.Writer { return outputStream{o, name} }

func (s outputStream) Write(p []byte) (int, error) {
	if err := s.send(map[string]any{"chunk": map[string]any{"stream": s.name, "data": p}}); err != nil {
		return 0, err
	}
	return len(p), nil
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
// the venue by identity, runs the command and streams chunk frames and one exit frame.
func (s *Server) Exec(stream pb.Charly_ExecServer) error { return callerror.Answer(s.exec(stream)) }

func (s *Server) exec(stream pb.Charly_ExecServer) error {
	first, err := stream.Recv()
	if errors.Is(err, io.EOF) {
		return callerror.Errorf("invalid", "the exec stream ended before its input frame")
	}
	if err != nil {
		return err
	}
	if err := checkRequest("exec", first.GetHeaderJson(), first.GetInputJson()); err != nil {
		return err
	}
	var in spec.ExecInput
	if err := json.Unmarshal(first.GetInputJson(), &in); err != nil {
		return callerror.Errorf("invalid", "exec: %s", err)
	}
	if s.OnVenue == nil {
		return callerror.Errorf("unavailable", "host runs no command in a venue")
	}
	ctx := stream.Context()
	call, ex, err := s.OnVenue(ctx, in.Identity, first.GetHeaderJson())
	if err != nil {
		return err
	}
	script := execScript(in.Command)

	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	defer context.AfterFunc(call, func() { stop(context.Cause(call)) })()
	input, err := execInput(stream, first, stop)
	if err != nil {
		return err
	}
	if input != nil {
		defer func() { _ = input.Close() }()
	}

	late, giveUp := context.WithCancelCause(context.Background())
	defer giveUp(nil)
	defer context.AfterFunc(ctx, func() { time.AfterFunc(cmp.Or(s.execGrace, proc.CallGrace), func() { giveUp(context.Cause(ctx)) }) })()
	out := &output{stream: stream, stop: stop, late: late}
	exit, err := specexec.RunAs(ctx, ex, script, in.Run_as, spec.Stdio{In: input, Out: out.of("stdout"), Err: out.of("stderr")})
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if err != nil {
		return callerror.Errorf("unavailable", "exec: the command did not run in the venue %q: %s", in.Identity, err)
	}
	return out.send(map[string]any{"exit": map[string]any{"exit_status": exit}})
}

// execInput is the input of the command, up to the end of the plugin's messages, or nil when its first message has no
// chunk of `stdin`: then a further message is refused. A message that is no such chunk stops the call.
func execInput(stream pb.Charly_ExecServer, first *pb.TerminalFrame, stop context.CancelCauseFunc) (io.ReadCloser, error) {
	if len(first.GetStreamJson()) == 0 {
		go func() {
			if _, err := stream.Recv(); err == nil {
				stop(callerror.Errorf("invalid", "exec: a message follows, and the first one announces no input"))
			}
		}()
		return nil, nil
	}
	start, err := stdinChunk(first)
	if err != nil {
		return nil, err
	}
	input, to := io.Pipe()
	go func() {
		for data := start; ; {
			if _, err := to.Write(data); err != nil {
				return // the command has ended
			}
			frame, err := stream.Recv()
			if err != nil {
				_ = to.CloseWithError(err) // io.EOF is the end of the input
				return
			}
			if data, err = stdinChunk(frame); err != nil {
				stop(err)
				_ = to.CloseWithError(err)
				return
			}
		}
	}()
	return input, nil
}

// stdinChunk is what a message adds to the input of the command.
func stdinChunk(frame *pb.TerminalFrame) ([]byte, error) {
	var m spec.StreamWire
	if err := climodel.DecodeReceivedJSON("#Stream", frame.GetStreamJson(), &m); err != nil {
		return nil, callerror.Errorf("invalid", "exec: %s", err)
	}
	if m.Chunk == nil || m.Chunk.Stream != "stdin" {
		return nil, callerror.Errorf("invalid", "exec: a command takes chunks of stdin")
	}
	data, err := base64.StdEncoding.DecodeString(string(m.Chunk.Data))
	if err != nil {
		return nil, callerror.Errorf("invalid", "exec: #StreamChunk.data: %s", err)
	}
	return data, nil
}

// state gives the store and the scope of the caller in it. The scope comes first: core learns of the request by it, also
// when the store does not open.
func (s *Server) state(ctx context.Context, row string, identity spec.Ref, headerJSON []byte) (*statestore.Store, *statestore.Scope, error) {
	if s.ScopeFor == nil {
		return nil, nil, callerror.Errorf("unavailable", "host has no scope for a caller")
	}
	scope, err := s.ScopeFor(ctx, row, identity, headerJSON)
	if err != nil {
		return nil, nil, callerror.Answer(err)
	}
	if s.Store == nil {
		return nil, nil, callerror.Errorf("unavailable", "host has no state store")
	}
	store, err := s.Store()
	if err != nil {
		return nil, nil, callerror.Errorf("unavailable", "the state store does not open: %s", err)
	}
	return store, scope, nil
}

// Get answers the `get` row (D-PROTO-13): one store entry by its key, in the caller's scope.
func (s *Server) Get(ctx context.Context, in *pb.GetInput) (*pb.GetOutput, error) {
	if err := checkRequest("get", in.GetHeaderJson(), in.GetGet()); err != nil {
		return nil, err
	}
	var key spec.StoreKeyWire
	if err := json.Unmarshal(in.GetGet(), &key); err != nil {
		return nil, callerror.Errorf("invalid", "get: #StoreKey: %s", err)
	}
	switch {
	case key.Secret != "":
		return s.getSecret(ctx, key.Secret, in.GetHeaderJson())
	case key.Document != nil && s.OnDocument != nil:
		documents, err := s.OnDocument(ctx, in.GetHeaderJson())
		return entry(spec.StoreValueWire{Document: &documents}, err)
	case key.Command != nil && s.OnCommand != nil:
		commands, err := s.OnCommand(ctx, in.GetHeaderJson())
		return entry(spec.StoreValueWire{Command: &commands}, err)
	case key.Node != nil && s.OnNode != nil:
		nodes, err := s.OnNode(ctx, *key.Node, in.GetHeaderJson())
		return entry(spec.StoreValueWire{Node: &nodes}, err)
	case key.Release != "" && s.OnRelease != nil:
		release, err := s.OnRelease(ctx, key.Release, in.GetHeaderJson())
		return entry(spec.StoreValueWire{Release: release}, err)
	case key.HostPath != "" && s.OnHostPath != nil:
		path, err := s.OnHostPath(ctx, key.HostPath, in.GetHeaderJson())
		return entry(spec.StoreValueWire{HostPath: path}, err)
	case key.Artifact != "" && s.OnArtifact != nil:
		dir, err := s.OnArtifact(ctx, key.Artifact, in.GetHeaderJson())
		return entry(spec.StoreValueWire{Artifact: dir}, err)
	case key.Publication != nil && s.OnPublication != nil:
		published, err := s.OnPublication(ctx, key.Publication.Identity, in.GetHeaderJson())
		return entry(spec.StoreValueWire{Publication: &published}, err)
	case key.PluginPackage != nil && s.OnPluginPackage != nil:
		packages, err := s.OnPluginPackage(ctx, in.GetHeaderJson())
		return entry(spec.StoreValueWire{PluginPackage: &packages}, err)
	}
	if key.LocalDocument != nil {
		return s.getLocalDocument(ctx, in.GetHeaderJson())
	}
	var of spec.Ref
	if key.State != nil {
		of = key.State.Identity
	}
	store, scope, err := s.state(ctx, "get", of, in.GetHeaderJson())
	if err != nil {
		return nil, err
	}
	if key.Config != nil && s.OnConfig != nil {
		if scope.Config, err = s.OnConfig(ctx, in.GetHeaderJson()); err != nil {
			return nil, callerror.Answer(err)
		}
	}
	return store.ServeGet(scope, in)
}

func (s *Server) getSecret(ctx context.Context, name spec.Name, headerJSON []byte) (*pb.GetOutput, error) {
	if s.OnSecret == nil {
		return nil, callerror.Errorf("unavailable", "host serves no secret")
	}
	value, err := s.OnSecret(ctx, name, headerJSON)
	return entry(spec.StoreValueWire{Secret: &value}, err)
}

// entry is the answer of a store that core serves itself, or err.
func entry(value spec.StoreValueWire, err error) (*pb.GetOutput, error) {
	if err != nil {
		return nil, callerror.Answer(err)
	}
	out, err := json.Marshal(value)
	return &pb.GetOutput{Get: out}, err
}

func (s *Server) putSecret(ctx context.Context, name spec.Name, value spec.Base64, headerJSON []byte) (*pb.PutOutput, error) {
	if s.OnPutSecret == nil {
		return nil, callerror.Errorf("unavailable", "host serves no secret")
	}
	return stored(s.OnPutSecret(ctx, name, value, headerJSON))
}

// stored is the answer of a store that core writes itself, or err.
func stored(digest spec.Digest, err error) (*pb.PutOutput, error) {
	if err != nil {
		return nil, callerror.Answer(err)
	}
	out, err := json.Marshal(spec.PutOutput{Digest: digest})
	return &pb.PutOutput{Put: out}, err
}

func (s *Server) getLocalDocument(ctx context.Context, headerJSON []byte) (*pb.GetOutput, error) {
	if s.OnGetLocalDocument == nil {
		return nil, callerror.Errorf("unavailable", "host serves no local document")
	}
	doc, err := s.OnGetLocalDocument(ctx, headerJSON)
	if err != nil {
		return nil, callerror.Answer(err)
	}
	out, err := json.Marshal(spec.StoreValueWire{LocalDocument: &doc})
	return &pb.GetOutput{Get: out}, err
}

func (s *Server) putLocalDocument(ctx context.Context, doc spec.LocalDocument, headerJSON []byte) (*pb.PutOutput, error) {
	if s.OnPutLocalDocument == nil {
		return nil, callerror.Errorf("unavailable", "host serves no local document")
	}
	return stored(s.OnPutLocalDocument(ctx, doc, headerJSON))
}

func (s *Server) putArtifact(ctx context.Context, dir spec.Directory, headerJSON []byte) (*pb.PutOutput, error) {
	if s.OnPutArtifact == nil {
		return nil, callerror.Errorf("unavailable", "host serves no artifact")
	}
	return stored(s.OnPutArtifact(ctx, dir, headerJSON))
}

// Put answers the `put` row: one store write, in the caller's scope.
func (s *Server) Put(ctx context.Context, in *pb.PutInput) (*pb.PutOutput, error) {
	if err := checkRequest("put", in.GetHeaderJson(), in.GetPut()); err != nil {
		return nil, err
	}
	var put spec.PutInputWire
	if err := json.Unmarshal(in.GetPut(), &put); err != nil {
		return nil, callerror.Errorf("invalid", "put: #PutInput: %s", err)
	}
	if name, named := put.Key.(string); named && put.Secret != nil {
		return s.putSecret(ctx, spec.Name(name), *put.Secret, in.GetHeaderJson())
	}
	if put.LocalDocument != nil {
		return s.putLocalDocument(ctx, *put.LocalDocument, in.GetHeaderJson())
	}
	if put.Artifact != "" {
		return s.putArtifact(ctx, put.Artifact, in.GetHeaderJson())
	}
	var of struct {
		Key spec.StateKey `json:"key"`
	}
	if put.State != nil {
		if err := json.Unmarshal(in.GetPut(), &of); err != nil {
			return nil, callerror.Errorf("invalid", "put: #StateKey: %s", err)
		}
	}
	store, scope, err := s.state(ctx, "put", of.Key.Identity, in.GetHeaderJson())
	if err != nil {
		return nil, err
	}
	return store.ServePut(scope, in)
}

// List answers the `list` row (D-PROTO-20): the names of the entries of one store, in the caller's scope.
func (s *Server) List(ctx context.Context, in *pb.ListInput) (*pb.ListOutput, error) {
	if err := checkRequest("list", in.GetHeaderJson(), in.GetList()); err != nil {
		return nil, err
	}
	var list spec.ListInput
	if err := json.Unmarshal(in.GetList(), &list); err != nil {
		return nil, callerror.Errorf("invalid", "list: #ListInput: %s", err)
	}
	if list.Store != "secret" {
		store, scope, err := s.state(ctx, "list", "", in.GetHeaderJson())
		if err != nil {
			return nil, err
		}
		return store.ServeList(scope, in)
	}
	if s.OnListSecret == nil {
		return nil, callerror.Errorf("unavailable", "host serves no secret")
	}
	names, err := s.OnListSecret(ctx, in.GetHeaderJson())
	if err != nil {
		return nil, callerror.Answer(err)
	}
	out, err := json.Marshal(spec.NameList{Name: names})
	return &pb.ListOutput{List: out}, err
}

// Delete answers the `delete` row (D-PROTO-20): one entry of a store goes, in the caller's scope.
func (s *Server) Delete(ctx context.Context, in *pb.DeleteInput) (*pb.DeleteOutput, error) {
	if err := checkRequest("delete", in.GetHeaderJson(), in.GetDelete()); err != nil {
		return nil, err
	}
	var entry spec.DeleteInputWire
	if err := json.Unmarshal(in.GetDelete(), &entry); err != nil {
		return nil, callerror.Errorf("invalid", "delete: #DeleteInput: %s", err)
	}
	if entry.Secret == "" {
		store, scope, err := s.state(ctx, "delete", "", in.GetHeaderJson())
		if err != nil {
			return nil, err
		}
		return store.ServeDelete(scope, in)
	}
	if s.OnDeleteSecret == nil {
		return nil, callerror.Errorf("unavailable", "host serves no secret")
	}
	if err := s.OnDeleteSecret(ctx, entry.Secret, in.GetHeaderJson()); err != nil {
		return nil, callerror.Answer(err)
	}
	return &pb.DeleteOutput{Delete: []byte(`{}`)}, nil
}

// Commit answers the `commit` row: the transaction `put` cannot express, in the caller's scope.
func (s *Server) Commit(ctx context.Context, in *pb.CommitInput) (*pb.CommitOutput, error) {
	if err := checkRequest("commit", in.GetHeaderJson(), in.GetCommit()); err != nil {
		return nil, err
	}
	var of spec.CommitInput
	if err := json.Unmarshal(in.GetCommit(), &of); err != nil {
		return nil, callerror.Errorf("invalid", "commit: #CommitInput: %s", err)
	}
	store, scope, err := s.state(ctx, "commit", of.Identity, in.GetHeaderJson())
	if err != nil {
		return nil, err
	}
	return store.ServeCommit(scope, in)
}
