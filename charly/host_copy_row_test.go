package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// terminalDriver is the driver plugin of the tests: it answers `venue` with the accesses the test gives, `copy` with
// the archive of the caller or the chunks it has to send, and `console` by echoing the caller's chunks.
type terminalDriver struct {
	pb.UnimplementedCharlyServer
	venue   string   // #VenueOutput JSON: the venue and the accesses it declares (D-VENUE-2)
	from    []string // the chunks of stdout a `from` copy sends
	echo    bool     // console: send each chunk of stdin back as a chunk of stdout
	sendBad string   // console: a #Stream arm that is none, sent first
	hangs   bool     // venue: give no answer, and end with the call
	started chan struct{}
	ended   chan error // what ended the console call: io.EOF at the end of the caller's messages, else the error

	mu        sync.Mutex
	venueAsks int
	venueFor  string   // the deployment that the last call of venue is about
	calledFor []string // the row and the deployment of each other call
	copies    []spec.CopyInput
	archives  [][]byte
	consoles  []spec.NodeInput
}

func (d *terminalDriver) Venue(ctx context.Context, in *pb.VenueInput) (*pb.VenueOutput, error) {
	var header spec.CallHeader
	if err := json.Unmarshal(in.GetHeaderJson(), &header); err != nil {
		return nil, err
	}
	call, _ := hostCoreCallByID(string(header.CallID))
	d.mu.Lock()
	d.venueAsks++
	d.venueFor = call.Identity
	d.mu.Unlock()
	if d.hangs {
		close(d.started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return &pb.VenueOutput{Venue: []byte(d.venue)}, nil
}

func (d *terminalDriver) Copy(stream pb.Charly_CopyServer) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	d.called(opCopy, first.GetHeaderJson())
	var in spec.CopyInput
	if err := json.Unmarshal(first.GetInputJson(), &in); err != nil {
		return callerror.Errorf("invalid", "copy: %s", err)
	}
	d.mu.Lock()
	d.copies = append(d.copies, in)
	d.mu.Unlock()
	if in.From != "" {
		for _, chunk := range d.from {
			if err := stream.Send(&pb.TerminalFrame{StreamJson: []byte(chunk)}); err != nil {
				return err
			}
		}
		return nil
	}
	var archive []byte
	for {
		frame, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		var m spec.StreamWire
		if err := json.Unmarshal(frame.GetStreamJson(), &m); err != nil {
			return callerror.Errorf("invalid", "copy: %s", err)
		}
		if m.Chunk == nil || m.Chunk.Stream != "stdin" {
			return callerror.Errorf("invalid", "copy: the archive comes in chunks of stdin")
		}
		data, err := base64.StdEncoding.DecodeString(string(m.Chunk.Data))
		if err != nil {
			return callerror.Errorf("invalid", "copy: %s", err)
		}
		archive = append(archive, data...)
	}
	d.mu.Lock()
	d.archives = append(d.archives, archive)
	d.mu.Unlock()
	return nil
}

func (d *terminalDriver) Log(in *pb.LogInput, stream pb.Charly_LogServer) error {
	d.called(opLog, in.GetHeaderJson())
	return stream.Send(&pb.StreamFrame{ReplyJson: []byte(`{}`)})
}

// called records the row and the deployment that core's call is about.
func (d *terminalDriver) called(row string, raw []byte) {
	var header spec.CallHeader
	_ = json.Unmarshal(raw, &header) // a header that is none names no call
	call, _ := hostCoreCallByID(string(header.CallID))
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calledFor = append(d.calledFor, row+" of "+call.Identity)
}

func (d *terminalDriver) Console(stream pb.Charly_ConsoleServer) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	d.called(opConsole, first.GetHeaderJson())
	var in spec.NodeInput
	if err := json.Unmarshal(first.GetInputJson(), &in); err != nil {
		return callerror.Errorf("invalid", "console: %s", err)
	}
	d.mu.Lock()
	d.consoles = append(d.consoles, in)
	d.mu.Unlock()
	if d.sendBad != "" {
		if err := stream.Send(&pb.TerminalFrame{StreamJson: []byte(d.sendBad)}); err != nil {
			return err
		}
	}
	if d.started != nil {
		close(d.started)
	}
	end := func(err error) error {
		if d.ended != nil {
			d.ended <- err
		}
		return err
	}
	for {
		frame, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return end(nil)
		}
		if err != nil {
			return end(err)
		}
		if !d.echo {
			continue
		}
		var m spec.StreamWire
		if err := json.Unmarshal(frame.GetStreamJson(), &m); err != nil {
			return end(callerror.Errorf("invalid", "console: %s", err))
		}
		if m.Chunk != nil && m.Chunk.Stream == "stdin" {
			reply, err := json.Marshal(map[string]any{"chunk": map[string]any{"stream": "stdout", "data": string(m.Chunk.Data)}})
			if err != nil {
				return end(err)
			}
			if err := stream.Send(&pb.TerminalFrame{StreamJson: reply}); err != nil {
				return end(err)
			}
		}
	}
}

// aVenue is a venue output with these accesses (#VenueFields, D-VENUE-2).
func aVenue(access ...string) string {
	raw, _ := json.Marshal(map[string]any{"container": map[string]any{"driver": "podman", "name": "web"}, "access": access})
	return string(raw)
}

// terminalProject is a project with a deployment node `app` (kind pod), a local `here` inside it, and a candy `web` it is made from, the driver
// plugin serving the rows of methods, and a command `cp` whose call asks core for a row.
func terminalProject(t *testing.T, driver *terminalDriver, methods ...spec.Word) (*loadedProject, pb.CharlyClient, []byte, string) {
	t.Helper()
	t.Setenv("CHARLY_CONFIG_HOME", writeTree(t, map[string]string{spec.UnifiedFileName: ""}))
	before := builtinPlugins
	t.Cleanup(func() { builtinPlugins = before })
	podman := builtinPlugin{Repo: "github.com/opencharly/plugin-podman", Rev: "b0", Tag: "v0", Tree: fstest.MapFS{
		spec.UnifiedFileName: {Data: []byte("podman:\n  module: m\n  provide: {driver: {podman: {}}}\n")},
	}}
	builtinPlugins = append(schemaBuiltins(), podman)
	running(t, pluginKey(podman.Repo, "b0"), overSocket(t, driver), "driver:podman", methods...)

	p, _ := loadOf(t, "app: {pod: {description: d, from: web, here: {local: {description: d}}}}\nweb: {description: d, from: lib.base}\n", "base: {source: {url: 'https://example.com/x'}}\n")
	theProject.outcome.Store(&loadOutcome{project: p})
	t.Cleanup(func() { theProject.outcome.Store(nil) })

	caller := servingPlugin{Key: "user@v1", Provide: []spec.Key{"subcommand:cp"}, APIs: []spec.Word{"x"}}
	knowCaller(t, caller)
	id := fmt.Sprintf("%032x", len(t.Name()))
	recordCoreCall(id, hostCoreCall{Key: "subcommand:cp", Context: inTheProject(t)})
	t.Cleanup(func() { forgetCoreCall(id) })
	header, err := json.Marshal(spec.CallHeader{
		CallID: spec.CallId(id), Key: "kind:pod", Project: spec.Digest("sha256:" + strings.Repeat("0", 64)), Deadline: "60s", Grace: "10s",
	})
	if err != nil {
		t.Fatal(err)
	}
	return p, overSocket(t, coreHostServerFor(caller.Key)), header, id
}

// openCopy sends the first frame of a `copy` and returns the call.
func openCopy(t *testing.T, host pb.CharlyClient, header []byte, id, request string) pb.Charly_CopyClient {
	t.Helper()
	stream, err := host.Copy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&pb.TerminalFrame{InputJson: []byte(request), HeaderJson: header, CallId: id}); err != nil {
		t.Fatal(err)
	}
	return stream
}

// openConsole sends the first frame of a `console` and returns the call.
func openConsole(t *testing.T, ctx context.Context, host pb.CharlyClient, header []byte, id, request string) pb.Charly_ConsoleClient {
	t.Helper()
	stream, err := host.Console(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&pb.TerminalFrame{InputJson: []byte(request), HeaderJson: header, CallId: id}); err != nil {
		t.Fatal(err)
	}
	return stream
}

// chunk is one #Stream arm of a chunk of the stream word.
func chunk(stream, data string) []byte {
	return fmt.Appendf(nil, `{"chunk":{"stream":%q,"data":%q}}`, stream, base64.StdEncoding.EncodeToString([]byte(data)))
}

// TestTheCopyRowCarriesTheArchiveBothWays (D-VENUE-1, D-VENUE-6, D-PROTO-10): for `into` the chunks of stdin the
// command sends reach the driver, which the load selects, and their end ends the archive; for `from` the driver's
// chunks of stdout reach the command. Core derives #CopyInput from the load and the venue declares the access.
func TestTheCopyRowCarriesTheArchiveBothWays(t *testing.T) {
	driver := &terminalDriver{venue: aVenue("exec", "copy", "log", "console", "forward"), from: []string{
		string(chunk("stdout", "one")), string(chunk("stdout", "two")),
	}}
	p, host, header, id := terminalProject(t, driver, "venue", "copy")

	into := openCopy(t, host, header, id, `{"identity":"app","into":"/srv/data"}`)
	for _, part := range []string{"the archive, ", "in two chunks"} {
		if err := into.Send(&pb.TerminalFrame{StreamJson: chunk("stdin", part)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := into.CloseSend(); err != nil {
		t.Fatal(err)
	}
	if _, err := into.Recv(); !errors.Is(err, io.EOF) {
		t.Fatalf("the `into` ended %v, want the end of the call", err)
	}

	from := openCopy(t, host, header, id, `{"identity":"app","from":"/etc/hosts"}`)
	if err := from.CloseSend(); err != nil {
		t.Fatal(err)
	}
	var got []string
	for {
		frame, err := from.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("the `from` ended %v", err)
		}
		got = append(got, string(frame.GetStreamJson()))
	}
	if !slices.Equal(got, driver.from) {
		t.Errorf("the `from` got %q, want %q", got, driver.from)
	}

	if len(driver.copies) != 2 {
		t.Fatalf("the driver was called %d times", len(driver.copies))
	}
	ref := p.refs[p.named["app"]]
	if in := driver.copies[0]; in.Identity != ref || in.Into != "/srv/data" || in.From != "" || in.Body["description"] != "d" || in.Reference["web"].Value["resolved"] != "web" {
		t.Errorf("the `into` driver input is %+v, want the identity %q", in, ref)
	}
	if in := driver.copies[1]; in.From != "/etc/hosts" || in.Into != "" {
		t.Errorf("the `from` driver input is %+v", in)
	}
	if len(driver.archives) != 1 || string(driver.archives[0]) != "the archive, in two chunks" {
		t.Errorf("the driver read the archive %q", driver.archives)
	}
	if driver.venueAsks != 2 {
		t.Errorf("the venue was asked %d times, want once per call", driver.venueAsks)
	}
}

// TestTheConsoleRowStreamsBothWays (D-VENUE-6, D-PROTO-10): what the command sends reaches the driver and what the
// driver sends reaches the command; the end of the caller's messages ends the call and the deployment runs on.
func TestTheConsoleRowStreamsBothWays(t *testing.T) {
	driver := &terminalDriver{venue: aVenue("exec", "console"), echo: true, ended: make(chan error, 1)}
	p, host, header, id := terminalProject(t, driver, "venue", "console")
	stream := openConsole(t, t.Context(), host, header, id, `{"identity":"app"}`)
	if err := stream.Send(&pb.TerminalFrame{StreamJson: chunk("stdin", "ls\n")}); err != nil {
		t.Fatal(err)
	}
	frame, err := stream.Recv()
	var answer spec.StreamWire
	if err == nil {
		err = json.Unmarshal(frame.GetStreamJson(), &answer)
	}
	if err != nil || answer.Chunk == nil || answer.Chunk.Stream != "stdout" ||
		string(answer.Chunk.Data) != base64.StdEncoding.EncodeToString([]byte("ls\n")) {
		t.Fatalf("the console answered %q and %v, want its own chunk back", frame.GetStreamJson(), err)
	}
	if err := stream.CloseSend(); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
		t.Fatalf("the console ended %v, want the end of the call", err)
	}
	if err := <-driver.ended; err != nil {
		t.Errorf("the driver ended %v, want the end of the caller's messages", err)
	}
	ref := p.refs[p.named["app"]]
	if len(driver.consoles) != 1 || driver.consoles[0].Identity != ref || driver.consoles[0].Body["description"] != "d" {
		t.Errorf("the console driver input is %+v, want the node %q", driver.consoles, ref)
	}
}

// TestTheCopyRowRefusesAVenueThatLacksTheAccess (D-VENUE-2, D-VENUE-5): a row the venue's access list does not name
// is refused, naming the venue, and the driver is never called; a driver that serves no venue row is unmet.
func TestTheCopyRowRefusesAVenueThatLacksTheAccess(t *testing.T) {
	driver := &terminalDriver{venue: aVenue("exec", "log"), echo: true}
	_, host, header, id := terminalProject(t, driver, "venue", "copy", "console")
	for name, c := range map[string]struct {
		open func() error
		want string
	}{
		"copy": {func() error {
			err := endOf(openCopy(t, host, header, id, `{"identity":"app","from":"/etc/hosts"}`))
			return err
		}, "the venue container does not serve copy"},
		"console": {func() error {
			err := endOf(openConsole(t, t.Context(), host, header, id, `{"identity":"app"}`))
			return err
		}, "the venue container does not serve console"},
	} {
		err := c.open()
		if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "(D-VENUE-2)") {
			t.Errorf("%s: got %v, want invalid: %q naming the venue", name, err, c.want)
		}
	}
	if len(driver.copies) != 0 || len(driver.consoles) != 0 {
		t.Errorf("the driver was called: copy %d, console %d", len(driver.copies), len(driver.consoles))
	}
}

// TestTheCopyRowRefusesADriverWithoutTheVenueRow: the accesses are the venue's declaration (D-VENUE-2), so a driver
// that serves no `venue` row cannot have its access checked and the row is unmet.
func TestTheCopyRowRefusesADriverWithoutTheVenueRow(t *testing.T) {
	driver := &terminalDriver{echo: true}
	_, host, header, id := terminalProject(t, driver, "copy")
	err := endOf(openCopy(t, host, header, id, `{"identity":"app","from":"/etc/hosts"}`))
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "serves no venue row") {
		t.Errorf("got %v, want unmet naming the missing venue row", err)
	}
}

// TestTheCopyRowRefusesWhatItMayNotCall (D-ROLE-7, D-ROLE-1, D-PROTO-6): a call core did not make, a caller that is
// no command or whose candy does not list the row, a request outside its definition, a node that is no deployment,
// and a driver that serves no such method are each refused, and the driver is never called.
func TestTheCopyRowRefusesWhatItMayNotCall(t *testing.T) {
	driver := &terminalDriver{venue: aVenue("copy", "console"), echo: true}
	_, host, header, id := terminalProject(t, driver, "venue", "copy")

	for name, c := range map[string]struct {
		request string
		code    codes.Code
		want    string
	}{
		"no direction":                 {`{"identity":"app"}`, codes.InvalidArgument, "callerRequest.copy"},
		"both directions":              {`{"identity":"app","into":"/a","from":"/b"}`, codes.InvalidArgument, "callerRequest.copy"},
		"a relative path":              {`{"identity":"app","into":"data"}`, codes.InvalidArgument, "callerRequest.copy"},
		"a field it has not":           {`{"identity":"app","into":"/a","force":true}`, codes.InvalidArgument, "callerRequest.copy"},
		"no identity":                  {`{"into":"/a"}`, codes.InvalidArgument, "callerRequest.copy"},
		"no node of the kind":          {`{"identity":"web","from":"/etc/hosts"}`, codes.InvalidArgument, "is of the kind candy, not pod"},
		"another driver's key":         {`{"identity":"app","from":"/etc/hosts"}`, codes.InvalidArgument, "a plugin may not send copy to driver:podman"},
		"an api the candy lists":       {`{"identity":"app","from":"/etc/hosts"}`, codes.InvalidArgument, "a plugin may not send copy to api:x"},
		"a kind that is no deployment": {`{"identity":"web","from":"/etc/hosts"}`, codes.InvalidArgument, "which is no deployment"},
	} {
		var err error
		switch name {
		case "another driver's key":
			err = endOf(openCopyAt(t, host, header, id, "driver:podman", c.request))
		case "an api the candy lists":
			err = endOf(openCopyAt(t, host, header, id, "api:x", c.request))
		case "a kind that is no deployment":
			err = endOf(openCopyAt(t, host, header, id, "kind:candy", c.request))
		default:
			err = endOf(openCopy(t, host, header, id, c.request))
		}
		if status.Code(err) != c.code || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %v naming %q", name, err, c.code, c.want)
		}
	}

	// A console request is a #NodeRequest: an identity and nothing else.
	err := endOf(openConsole(t, t.Context(), host, header, id, `{"identity":"app","follow":true}`))
	if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "callerRequest.console") {
		t.Errorf("a console with a field it has not: got %v, want invalid: callerRequest.console", err)
	}

	if len(driver.copies) != 0 || len(driver.consoles) != 0 {
		t.Errorf("the driver was called: copy %d, console %d", len(driver.copies), len(driver.consoles))
	}
}

// TestTheCopyRowRefusesACallCoreDidNotMake (D-PROTO-12): a call id core never recorded is refused before any driver.
func TestTheCopyRowRefusesACallCoreDidNotMake(t *testing.T) {
	driver := &terminalDriver{venue: aVenue("copy")}
	_, host, header, id := terminalProject(t, driver, "venue", "copy")
	forgetCoreCall(id)
	err := endOf(openCopy(t, host, header, id, `{"identity":"app","from":"/etc/hosts"}`))
	if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "is not a core-issued call") {
		t.Errorf("got %v, want invalid: not a core-issued call", err)
	}
}

// TestTheCopyRowRefusesARowTheDriverDoesNotServe (D-ROLE-1): the driver is asked nothing when it leaves the row out.
func TestTheCopyRowRefusesARowTheDriverDoesNotServe(t *testing.T) {
	driver := &terminalDriver{venue: aVenue("copy")}
	_, host, header, id := terminalProject(t, driver, "venue")
	err := endOf(openCopy(t, host, header, id, `{"identity":"app","from":"/etc/hosts"}`))
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "serves no such method") {
		t.Errorf("got %v, want unmet: the driver serves no such method", err)
	}
	if len(driver.copies) != 0 {
		t.Errorf("the driver was called %d times", len(driver.copies))
	}
}

// TestTheConsoleRowPassesTheCallersCancelToTheDriver (D-PROTO-8): when the caller ends its call, the driver sees the
// call canceled, and the deployment runs on.
func TestTheConsoleRowPassesTheCallersCancelToTheDriver(t *testing.T) {
	driver := &terminalDriver{venue: aVenue("console"), started: make(chan struct{}), ended: make(chan error, 1)}
	_, host, header, id := terminalProject(t, driver, "venue", "console")
	ctx, cancel := context.WithCancel(inTheProject(t))
	defer cancel()
	stream := openConsole(t, ctx, host, header, id, `{"identity":"app"}`)
	select {
	case <-driver.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the driver never got the console's first frame")
	}
	cancel()
	if _, err := stream.Recv(); err == nil {
		t.Error("the caller's stream ended without its cancel")
	}
	select {
	case err := <-driver.ended:
		if status.Code(err) != codes.Canceled && !errors.Is(err, context.Canceled) {
			t.Errorf("the driver ended %v, want the call canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the driver's console call did not end with the caller's cancel")
	}
}

// openCopyAt is openCopy under another key in the call header.
func openCopyAt(t *testing.T, host pb.CharlyClient, header []byte, id, key, request string) pb.Charly_CopyClient {
	t.Helper()
	var h spec.CallHeader
	if err := json.Unmarshal(header, &h); err != nil {
		t.Fatal(err)
	}
	h.Key = spec.Key(key)
	raw, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	return openCopy(t, host, raw, id, request)
}

// endOf reads a terminal call to its end and answers the error that ended it, nil at the end of the call.
func endOf(recv interface {
	Recv() (*pb.TerminalFrame, error)
}) error {
	for {
		_, err := recv.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// TestTheCopyRowRefusesWhileResolvingOrValidating (D-ROLE-8): the derived input reads a node's resolved references, so a
// request made while a node is resolved, or while nodes are validated, is refused before the driver is called.
func TestTheCopyRowRefusesWhileResolvingOrValidating(t *testing.T) {
	driver := &terminalDriver{venue: aVenue("copy"), echo: true}
	_, host, header, id := terminalProject(t, driver, "venue", "copy")
	for name, c := range map[string]struct {
		context context.Context
		want    string
	}{
		"resolving":  {context.WithValue(inTheProject(t), resolvingKey{}, true), "being resolved"},
		"validating": {context.WithValue(inTheProject(t), validatingKey{}, []*loadedProject{{}}), "nothing runs in a venue while nodes are validated"},
	} {
		recordCoreCall(id, hostCoreCall{Key: "subcommand:cp", Context: c.context})
		err := endOf(openCopy(t, host, header, id, `{"identity":"app","from":"/etc/hosts"}`))
		if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want unmet naming %q", name, err, c.want)
		}
	}
	if len(driver.copies) != 0 || driver.venueAsks != 0 {
		t.Errorf("the driver was called: copy %d, venue %d", len(driver.copies), driver.venueAsks)
	}
}

// TestTheConsoleRowRefusesAMalformedArmAndEndsTheDriver (C3, D-PROTO-6, D-PROTO-8): a frame the caller may not send, or
// one that is no #Stream, is answered `invalid` and ends the driver's call too; the row does not wait for an input
// that never comes.
func TestTheConsoleRowRefusesAMalformedArmAndEndsTheDriver(t *testing.T) {
	for name, c := range map[string]struct {
		frame *pb.TerminalFrame
		want  string
	}{
		"a frame with input again": {&pb.TerminalFrame{InputJson: []byte(`{}`), StreamJson: chunk("stdin", "x")}, "one stream arm and nothing else"},
		"a stream arm it is none":  {&pb.TerminalFrame{StreamJson: []byte(`{"bogus":{}}`)}, "its stream: invalid"},
	} {
		driver := &terminalDriver{venue: aVenue("console"), started: make(chan struct{}), ended: make(chan error, 1)}
		_, host, header, id := terminalProject(t, driver, "venue", "console")
		stream := openConsole(t, t.Context(), host, header, id, `{"identity":"app"}`)
		select {
		case <-driver.started:
		case <-time.After(10 * time.Second):
			t.Fatal("the driver never got the console's first frame")
		}
		if err := stream.Send(c.frame); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- endOf(stream) }()
		select {
		case err := <-done:
			if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: got %v, want invalid naming %q", name, err, c.want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: the row waits for a driver input that never comes", name)
		}
		select {
		case err := <-driver.ended:
			if status.Code(err) != codes.Canceled && !errors.Is(err, context.Canceled) {
				t.Errorf("%s: the driver ended %v, want the call ended", name, err)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("%s: the driver's call did not end", name)
		}
	}
}

// TestOpenTerminalRowHoldsTheDerivedInputToItsDefinition (D-PROTO-6, D-PROTO-8): what core derives is held to the row's
// input definition before the driver is called, and a call that is over starts nothing.
func TestOpenTerminalRowHoldsTheDerivedInputToItsDefinition(t *testing.T) {
	opened := false
	prov := provider{&pluginInstance{}, "p@v1", spec.Key("driver:podman")}
	open := func(context.Context) (driverTerminal, error) {
		opened = true
		return nil, callerror.Errorf("unavailable", "opened")
	}
	if _, _, err := openTerminalRow(t.Context(), prov, opCopy, "web", []byte(`{"nonsense":1}`), open); err == nil || !strings.Contains(err.Error(), "its request") || opened {
		t.Errorf("a request outside #CopyInput: got %v (opened: %t), want invalid: its request", err, opened)
	}
	valid, err := json.Marshal(spec.CopyInput{Identity: "web", Body: spec.Opaque{}, Reference: map[string]spec.Resolved{}, Into: "/srv"})
	if err != nil {
		t.Fatal(err)
	}
	over, end := context.WithCancel(inTheProject(t))
	end()
	if _, _, err := openTerminalRow(over, prov, opCopy, "web", valid, open); !errors.Is(err, context.Canceled) || opened {
		t.Errorf("a call that is over: got %v (opened: %t), want canceled", err, opened)
	}
}

// TestVenueAccessReadsOneVenueWithItsAccesses (D-VENUE-2): a resolved venue output carries one arm and an access list of
// words — the call already held the driver's answer to #VenueOutput (D-PROTO-6) — and the row reads the list from it.
func TestVenueAccessReadsOneVenueWithItsAccesses(t *testing.T) {
	arm, accesses := venueAccess(spec.VenueOutput{
		"via": map[string]any{}, "display": map[string]any{}, "container": map[string]any{}, "access": []any{"copy", "console"},
	})
	if arm != "container" || !slices.Equal(accesses, []string{"copy", "console"}) {
		t.Errorf("got %q %q, want container [copy console]", arm, accesses)
	}
}

// TestACopyRowRefusesAMalformedCallerArm (C8, D-PROTO-6): a frame the caller may not send, or one that is no #Stream,
// inside a copy `into` is refused `invalid` before anything reaches the driver.
func TestACopyRowRefusesAMalformedCallerArm(t *testing.T) {
	for name, c := range map[string]struct {
		frame *pb.TerminalFrame
		want  string
	}{
		"a frame with input again": {&pb.TerminalFrame{InputJson: []byte(`{}`), StreamJson: chunk("stdin", "x")}, "one stream arm and nothing else"},
		"a stream arm it is none":  {&pb.TerminalFrame{StreamJson: []byte(`{"bogus":{}}`)}, "copy driver"},
	} {
		driver := &terminalDriver{venue: aVenue("copy")}
		_, host, header, id := terminalProject(t, driver, "venue", "copy")
		stream := openCopy(t, host, header, id, `{"identity":"app","into":"/srv"}`)
		if err := stream.Send(c.frame); err != nil {
			t.Fatal(err)
		}
		err := endOf(stream)
		if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want invalid naming %q", name, err, c.want)
		}
	}
}

// TestADriverMalformedArmIsRefused (C8, D-PROTO-6): a driver's frame that is no #Stream, relayed on a copy or on a
// console, is refused `invalid` by core before it reaches the command.
func TestADriverMalformedArmIsRefused(t *testing.T) {
	bad := `{"bogus":{}}`
	copyDriver := &terminalDriver{venue: aVenue("copy"), from: []string{bad}}
	_, host, header, id := terminalProject(t, copyDriver, "venue", "copy")
	stream := openCopy(t, host, header, id, `{"identity":"app","from":"/etc/hosts"}`)
	if err := stream.CloseSend(); err != nil {
		t.Fatal(err)
	}
	if err := endOf(stream); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "copy driver") || !strings.Contains(err.Error(), "its stream") {
		t.Errorf("the copy's driver arm: got %v, want invalid naming its stream", err)
	}

	consoleDriver := &terminalDriver{venue: aVenue("console"), started: make(chan struct{}), sendBad: bad}
	_, host, header, id = terminalProject(t, consoleDriver, "venue", "console")
	stream2 := openConsole(t, t.Context(), host, header, id, `{"identity":"app"}`)
	if err := endOf(stream2); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "console driver") || !strings.Contains(err.Error(), "its stream") {
		t.Errorf("the console's driver arm: got %v, want invalid naming its stream", err)
	}
}
