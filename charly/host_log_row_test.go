package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/transport"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/charly/charly/internal/hostsvc"
)

// logDriver is the driver plugin of the tests: it answers `log` with the arms and the output it was given and records
// the input each call carried.
type logDriver struct {
	pb.CharlyClient
	asked   []spec.LogInput
	arms    []string
	reply   string
	noReply bool // ends the stream without the row's output
	err     error
	venue   string // what it answers to `venue`: without one, a venue that serves the log
}

func (d *logDriver) Venue(context.Context, *pb.VenueInput, ...grpc.CallOption) (*pb.VenueOutput, error) {
	return &pb.VenueOutput{Venue: []byte(cmp.Or(d.venue, aVenue("exec", "log")))}, nil
}

func (d *logDriver) Log(_ context.Context, in *pb.LogInput, _ ...grpc.CallOption) (pb.Charly_LogClient, error) {
	var got spec.LogInput
	if err := json.Unmarshal(in.GetLog(), &got); err != nil {
		return nil, err
	}
	d.asked = append(d.asked, got)
	frames := make([]*pb.StreamFrame, 0, len(d.arms)+1)
	for _, arm := range d.arms {
		frames = append(frames, &pb.StreamFrame{StreamJson: []byte(arm)})
	}
	if !d.noReply && d.err == nil {
		frames = append(frames, &pb.StreamFrame{ReplyJson: []byte(d.reply)})
	}
	return &logStream{frames: frames, err: d.err}, nil
}

// TestTheLogRowSendsNoRequestOutsideItsDefinition (D-PROTO-6): the #LogInput core sends the driver is held to its
// definition before the call, and a request that is not is refused without calling the driver.
func TestTheLogRowSendsNoRequestOutsideItsDefinition(t *testing.T) {
	key := spec.Key("driver:podman")
	served := provider{&pluginInstance{client: &logDriver{reply: `{}`}, methods: map[spec.Key][]spec.Word{key: {opLog}}}, "p@v1", key}
	in := spec.LogInput{Identity: "web", Body: spec.Opaque{}, Reference: map[string]spec.Resolved{"web": {Kind: "candy", Digest: "not-a-digest", Value: spec.Opaque{}}}}
	if _, err := callLogStream(t.Context(), served, "web", in, func([]byte) error { return nil }); status.Code(callerror.Answer(err)) != codes.InvalidArgument || err == nil || !strings.Contains(err.Error(), "its request") {
		t.Errorf("%v; want invalid: its request", err)
	}
}

// logStream is the client side of one `log` call of the fake driver.
type logStream struct {
	grpc.ClientStream
	frames []*pb.StreamFrame
	err    error
}

func (s *logStream) Recv() (*pb.StreamFrame, error) {
	if len(s.frames) == 0 {
		if s.err != nil {
			return nil, s.err
		}
		return nil, io.EOF
	}
	frame := s.frames[0]
	s.frames = s.frames[1:]
	return frame, nil
}

// logProject is a project with a deployment node `app` (kind pod) and a candy `web` it is made from, a running driver
// plugin serving `log` for the `podman` driver, and a command whose call asks core for it.
func logProject(t *testing.T, driver *logDriver, methods ...spec.Word) (*loadedProject, context.Context, []byte) {
	t.Helper()
	t.Setenv("CHARLY_CONFIG_HOME", writeTree(t, map[string]string{spec.UnifiedFileName: ""}))
	before := builtinPlugins
	t.Cleanup(func() { builtinPlugins = before })
	podman := builtinPlugin{Repo: "github.com/opencharly/plugin-podman", Rev: "b0", Tag: "v0", Tree: fstest.MapFS{
		spec.UnifiedFileName: {Data: []byte("podman:\n  module: m\n  provide: {driver: {podman: {}}}\n")},
	}}
	builtinPlugins = append(schemaBuiltins(), podman)
	running(t, pluginKey(podman.Repo, "b0"), driver, "driver:podman", methods...)

	p, _ := loadOf(t, "app: {pod: {description: d, from: web}}\nweb: {description: d, from: lib.base}\n", "base: {source: {url: 'https://example.com/x'}}\n")
	theProject.outcome.Store(&loadOutcome{project: p})
	t.Cleanup(func() { theProject.outcome.Store(nil) })
	ctx, header := asking(t, servingPlugin{Key: "user@v1", Provide: []spec.Key{"subcommand:log"}, APIs: []spec.Word{"log"}}, "subcommand:log", "")
	return p, ctx, header
}

// TestTheLogRowCallsTheDriverTheLoadSelects (D-ROLE-7, D-DRV-1, D-PROTO-10): core checks the #LogRequest, derives
// #LogInput from the load, calls the driver the local document selects, and relays its arms; #Done ends the stream.
func TestTheLogRowCallsTheDriverTheLoadSelects(t *testing.T) {
	driver := &logDriver{arms: []string{`{"chunk":{"stream":"stdout","data":"aGVsbG8K"}}`}, reply: `{}`}
	p, ctx, header := logProject(t, driver, "log", "venue")
	var arms []string
	reply, err := hostLogRow(ctx, "kind:pod", []byte(`{"identity":"app","follow":true}`), header, func(arm []byte) error {
		arms = append(arms, string(arm))
		return nil
	})
	if err != nil || string(reply) != `{}` || !slices.Equal(arms, driver.arms) {
		t.Fatalf("output %q, arms %q, %v; want %q, %q", reply, arms, err, `{}`, driver.arms)
	}
	if len(driver.asked) != 1 {
		t.Fatalf("the driver was asked %d times", len(driver.asked))
	}
	in := driver.asked[0]
	ref, ok := in.Reference["web"]
	if in.Identity != p.refs[p.named["app"]] || in.Body["description"] != "d" || in.Body["from"] != "web" || !in.Follow ||
		!ok || ref.Value["resolved"] != "web" || ref.Kind != "candy" {
		t.Errorf("the driver was asked %+v", in)
	}
	for _, arm := range driver.arms {
		if err := hostsvc.CheckStream([]byte(arm)); err != nil {
			t.Errorf("the arm %s: %v", arm, err)
		}
	}
}

// TestTheLogRowRefusesWhatItMayNotCall (D-ROLE-7, D-PROTO-6): a request with a field #LogRequest does not name, about
// a node of another kind, about a node that is no deployment or none of the call's project, or naming a driver is
// refused, and the driver is never called.
func TestTheLogRowRefusesWhatItMayNotCall(t *testing.T) {
	driver := &logDriver{reply: `{}`}
	_, ctx, header := logProject(t, driver, "log", "venue")
	for name, c := range map[string]struct {
		key, request string
		code         codes.Code
		want         string
	}{
		"a field the request does not name": {"kind:pod", `{"identity":"app","body":{}}`, codes.InvalidArgument, "callerRequest.log"},
		"a node of another kind":            {"kind:vm", `{"identity":"app"}`, codes.InvalidArgument, "is of the kind pod, not vm"},
		"a node that is no deployment":      {"kind:candy", `{"identity":"web"}`, codes.InvalidArgument, "which is no deployment"},
		"a node of no call's project":       {"kind:pod", `{"identity":"absent"}`, codes.NotFound, `"absent": it is no node of the call`},
		"a driver named by the request":     {"driver:podman", `{"identity":"app"}`, codes.InvalidArgument, "may not send log to driver:podman"},
		"an api key":                        {"api:log", `{"identity":"app"}`, codes.InvalidArgument, "may not send log to api:log"},
	} {
		if _, err := hostLogRow(ctx, c.key, []byte(c.request), header, func([]byte) error { return nil }); status.Code(callerror.Answer(err)) != c.code || err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %s: %s", name, err, c.code, c.want)
		}
	}
	if len(driver.asked) != 0 {
		t.Errorf("the driver was asked %+v", driver.asked)
	}
}

// TestTheLogOfAPodInAClusterComesFromTheDriverOfTheCluster (D-DRV-1): the driver of a cluster drives the pods written
// inside it, and so it has their logs.
func TestTheLogOfAPodInAClusterComesFromTheDriverOfTheCluster(t *testing.T) {
	pods, cluster := &logDriver{reply: `{}`}, &logDriver{reply: `{}`}
	logProject(t, pods, "log", "venue")
	kind := builtinPlugin{Repo: "github.com/opencharly/plugin-kind", Rev: "b0", Tag: "v0", Tree: fstest.MapFS{
		spec.UnifiedFileName: {Data: []byte("kind:\n  module: m\n  provide: {driver: {kind: {}}}\n")},
	}}
	builtinPlugins = append(builtinPlugins, kind)
	running(t, pluginKey(kind.Repo, "b0"), cluster, "driver:kind", "log", "venue")
	ctx, header := aProjectToRead(t)
	for _, node := range []string{"web", "work.app"} {
		if _, err := hostLogRow(ctx, "kind:pod", fmt.Appendf(nil, `{"identity":%q}`, node), header, func([]byte) error { return nil }); err != nil {
			t.Errorf("%s: %v", node, err)
		}
	}
	if len(pods.asked) != 1 || pods.asked[0].Identity != "web" || len(cluster.asked) != 1 || cluster.asked[0].Identity != "work.app" {
		t.Errorf("the driver of the pods was asked %+v, that of the cluster %+v", pods.asked, cluster.asked)
	}
}

// TestTheLogRowOfAVenueWithoutALog (D-VENUE-5): it is refused by the name of the venue, and the driver is not asked.
func TestTheLogRowOfAVenueWithoutALog(t *testing.T) {
	driver := &logDriver{reply: `{}`, venue: aVenue("exec")}
	_, ctx, header := logProject(t, driver, "log", "venue")
	_, err := hostLogRow(ctx, "kind:pod", []byte(`{"identity":"app"}`), header, func([]byte) error { return nil })
	if status.Code(callerror.Answer(err)) != codes.InvalidArgument || err == nil || !strings.Contains(err.Error(), "the venue container does not serve log") || len(driver.asked) != 0 {
		t.Errorf("%v, and the driver was asked %+v", err, driver.asked)
	}
}

// TestTheLogRowReportsAFailedDriverStream (D-PROTO-7, D-PROTO-6): an arm that is no #Stream, a stream that ends
// without the row's output, and an error of the driver each end the call with an error.
func TestTheLogRowReportsAFailedDriverStream(t *testing.T) {
	for name, c := range map[string]struct {
		driver *logDriver
		code   codes.Code
		want   string
	}{
		"an arm that is no #Stream":  {&logDriver{arms: []string{`{"chunk":{"stream":"terminal","data":""}}`}, reply: `{}`}, codes.InvalidArgument, "its stream"},
		"no output":                  {&logDriver{arms: []string{`{"chunk":{"stream":"stdout","data":"aGk="}}`}, noReply: true}, codes.InvalidArgument, "ended without the output"},
		"an answer that is no #Done": {&logDriver{reply: `[]`}, codes.InvalidArgument, "its answer"},
		"the driver failed":          {&logDriver{err: status.Error(codes.Unavailable, "engine down")}, codes.Unavailable, "engine down"},
	} {
		_, ctx, header := logProject(t, c.driver, "log", "venue")
		_, err := hostLogRow(ctx, "kind:pod", []byte(`{"identity":"app"}`), header, func([]byte) error { return nil })
		if status.Code(callerror.Answer(err)) != c.code || err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want %s: %s", name, err, c.code, c.want)
		}
	}
}

// TestTheLogRowCallsNoDriverForACallThatIsOver (D-PROTO-8): a call whose context has ended returns before any driver
// is asked.
func TestTheLogRowCallsNoDriverForACallThatIsOver(t *testing.T) {
	key := spec.Key("driver:podman")
	driver := &logDriver{reply: `{}`}
	served := provider{&pluginInstance{client: driver, methods: map[spec.Key][]spec.Word{key: {opLog}}}, "p@v1", key}
	over, end := context.WithCancel(inTheProject(t))
	end()
	in := spec.LogInput{Identity: "app", Body: spec.Opaque{}, Reference: map[string]spec.Resolved{}}
	_, err := callLogStream(over, served, "app", in, func([]byte) error { return nil })
	if !errors.Is(err, context.Canceled) || len(driver.asked) != 0 {
		t.Errorf("err %v, asked %d; want context.Canceled and no driver asked", err, len(driver.asked))
	}
}

// TestTheLogRowOfADriverThatServesItNot: a driver plugin the load selects that serves no `log` method is unmet.
func TestTheLogRowOfADriverThatServesItNot(t *testing.T) {
	driver := &logDriver{reply: `{}`}
	_, ctx, header := logProject(t, driver, "venue")
	_, err := hostLogRow(ctx, "kind:pod", []byte(`{"identity":"app"}`), header, func([]byte) error { return nil })
	if status.Code(callerror.Answer(err)) != codes.FailedPrecondition || err == nil || !strings.Contains(err.Error(), "serves no such method") {
		t.Errorf("%v", err)
	}
}

// TestTheLogRowOverTheHostSocket (D-PROTO-1, D-PROTO-10, D-ROLE-7): a plugin reaches the row as `Log` on the host
// service, and the frames it receives are the arms and, last and alone, the row's output, read with the one reader of
// a streaming call. A key no plugin may call is refused before any driver is asked.
func TestTheLogRowOverTheHostSocket(t *testing.T) {
	driver := &logDriver{arms: []string{`{"chunk":{"stream":"stdout","data":"aGVsbG8K"}}`, `{"chunk":{"stream":"stderr","data":"d2Fybgo="}}`}, reply: `{}`}
	logProject(t, driver, "log", "venue")
	const caller, id = "user@v1", "0123456789abcdef0123456789abcdef"
	recordCoreCall(id, hostCoreCall{Key: "subcommand:log", Context: inTheProject(t)})
	t.Cleanup(func() { forgetCoreCall(id) })
	client := overSocket(t, coreHostServerFor(caller))
	header := []byte(`{"call_id":"` + id + `","key":"kind:pod","project":"sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855","deadline":"60s","grace":"10s"}`)
	stream, err := client.Log(t.Context(), &pb.LogInput{Log: []byte(`{"identity":"app"}`), HeaderJson: header})
	if err != nil {
		t.Fatal(err)
	}
	var arms []string
	reply, err := transport.StreamReply(stream, func(arm []byte) error { arms = append(arms, string(arm)); return nil })
	if err != nil || string(reply) != `{}` || !slices.Equal(arms, driver.arms) {
		t.Errorf("output %q, arms %q, %v", reply, arms, err)
	}

	asked := len(driver.asked)
	refused, err := client.Log(t.Context(), &pb.LogInput{Log: []byte(`{"identity":"app"}`), HeaderJson: []byte(strings.Replace(string(header), `"kind:pod"`, `"driver:podman"`, 1))})
	if err == nil {
		_, err = refused.Recv()
	}
	if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "may not send log to driver:podman") {
		t.Errorf("a driver key: %v", err)
	}
	if len(driver.asked) != asked {
		t.Errorf("the driver was asked for a request core refused")
	}
}
