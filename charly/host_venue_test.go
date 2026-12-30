package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc"

	specexec "github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// inTheVenueOf is what a command has of the deployment `app`, whose driver answers its method `venue` with venue.
func inTheVenueOf(t *testing.T, venue string, methods ...spec.Word) (*specexec.Executor, context.Context, *terminalDriver) {
	t.Helper()
	driver := &terminalDriver{venue: venue, started: make(chan struct{})}
	_, host, header, _ := terminalProject(t, driver, methods...)
	var h spec.CallHeader
	if err := json.Unmarshal(header, &h); err != nil {
		t.Fatal(err)
	}
	ctx := specexec.ContextWithCallHeader(t.Context(), specexec.CallHeader{
		CallID: string(h.CallID), Key: string(h.Key), Deadline: string(h.Deadline), Grace: string(h.Grace), Project: string(h.Project),
	})
	return specexec.NewInProcExecutor(host, "app"), ctx, driver
}

// TestAPluginWorksInTheVenueTheDriverGives (D-VENUE-5): a command runs there, and a port of it has an address. The driver
// is asked each time, because a deployment that starts again may be somewhere else.
func TestAPluginWorksInTheVenueTheDriverGives(t *testing.T) {
	plugin, ctx, driver := inTheVenueOf(t, `{"shell":{},"access":["exec","copy","log","forward"]}`, "venue")
	if out, said, exit, err := plugin.RunCapture(ctx, "echo here; echo there >&2; exit 3"); out != "here\n" || said != "there\n" || exit != 3 || err != nil {
		t.Errorf("stdout %q, stderr %q, exit %d, error %v", out, said, exit, err)
	}
	if at, err := plugin.Forward(ctx, "db", 5432); at != "db:5432" || err != nil { // in a shell it is that address itself
		t.Errorf("the address %q, error %v", at, err)
	}
	if driver.venueAsks != 2 || driver.venueFor != "app" {
		t.Errorf("the driver was asked %d times for two requests, the last time about %q", driver.venueAsks, driver.venueFor)
	}
}

// TestAVenueIsRefusedByItsReason: `exec` and `forward` are held to what the driver serves and to what its venue does
// (D-VENUE-2). %s is the row in what they say.
func TestAVenueIsRefusedByItsReason(t *testing.T) {
	for name, c := range map[string]struct {
		venue   string
		methods []spec.Word
		says    string
	}{
		"the driver gives no venue":      {`{"shell":{},"access":["exec","forward"]}`, []spec.Word{"copy"}, "unmet: %s of app: the driver driver:podman serves no venue row"},
		"the venue lacks the access":     {aVenue("copy"), []spec.Word{"venue"}, "invalid: %s of app: the venue container does not serve"},
		"nothing runs a command there":   {`{"kube":{"context":"c","namespace":"web"},"access":["exec","copy","log","forward"]}`, []spec.Word{"venue"}, `unmet: %s of "app" needs a command there: venue kube: this arm defines no exec executor`},
		"the way to it lacks the access": {`{"shell":{},"via":{"shell":{},"access":["copy"]},"access":["exec","forward"]}`, []spec.Word{"venue"}, `unmet: %s of "app" needs a command there: venue shell does not serve exec`},
		"the answer is no venue at all":  {`{"access":["exec","forward"]}`, []spec.Word{"venue"}, "invalid: method.venue.output"},
	} {
		t.Run(name, func(t *testing.T) {
			plugin, ctx, _ := inTheVenueOf(t, c.venue, c.methods...)
			_, _, _, ran := plugin.RunCapture(ctx, "true")
			_, reached := plugin.Forward(ctx, "", 80)
			for row, err := range map[string]error{"exec": ran, "forward": reached} {
				if says := strings.ReplaceAll(c.says, "%s", row); err == nil || !strings.Contains(err.Error(), says) {
					t.Errorf("%s: %v, want it to say %q", row, err, says)
				}
			}
		})
	}
}

// TestWhatEndsAnExec (D-PROTO-8): the driver's answer is awaited no longer than the request and the call it is made for
// go on, and the command ends with that call.
func TestWhatEndsAnExec(t *testing.T) {
	for _, ends := range []string{"the request", "the call"} {
		driver := &terminalDriver{hangs: true, started: make(chan struct{})}
		_, _, header, id := terminalProject(t, driver, "venue")
		request, endRequest := context.WithCancel(withHostCaller(t.Context(), "user@v1"))
		defer endRequest()
		endCall := endable(id)
		go func() {
			<-driver.started
			if ends == "the call" {
				endCall()
			} else {
				endRequest()
			}
		}()
		if _, _, err := hostVenue(request, opExec, "app", header); err == nil || !strings.Contains(err.Error(), "canceled") {
			t.Errorf("%s ended while the driver was asked: %v", ends, err)
		}
	}

	driver := &terminalDriver{venue: `{"shell":{},"access":["exec"]}`}
	_, _, header, id := terminalProject(t, driver, "venue")
	endCall := endable(id)
	command, _, err := hostVenue(withHostCaller(t.Context(), "user@v1"), opExec, "app", header)
	if err != nil || command.Err() != nil {
		t.Fatalf("the command: %v, and its context: %v", err, command)
	}
	if endCall(); command.Err() == nil {
		t.Error("the command goes on after its call")
	}
}

// endable gives the call id a context that the test ends.
func endable(id string) context.CancelFunc {
	call, _ := hostCoreCallByID(id)
	var end context.CancelFunc
	call.Context, end = context.WithCancel(call.Context)
	recordCoreCall(id, call)
	return end
}

// TestAVenueIsRefusedWhileANodeIsResolved (D-ROLE-8) by the name of the row.
func TestAVenueIsRefusedWhileANodeIsResolved(t *testing.T) {
	_, _, header, id := terminalProject(t, &terminalDriver{}, "venue")
	call, _ := hostCoreCallByID(id)
	call.Context = context.WithValue(call.Context, resolvingKey{}, true)
	recordCoreCall(id, call)
	for _, row := range []string{"exec", "forward"} {
		if _, _, err := hostVenue(withHostCaller(t.Context(), "user@v1"), row, "app", header); err == nil || !strings.Contains(err.Error(), row+": a node is being resolved") {
			t.Errorf("%s: %v", row, err)
		}
	}
}

// changingKind serves a kind of the local document in file, which has the text then as soon as it was read once.
type changingKind struct {
	pickyKind
	t          *testing.T
	file, then string
}

func (k changingKind) Validate(ctx context.Context, in *pb.ValidateInput, opts ...grpc.CallOption) (*pb.ValidateOutput, error) {
	if err := os.WriteFile(k.file, []byte(k.then), 0o600); err != nil {
		k.t.Error(err)
	}
	return k.pickyKind.Validate(ctx, in, opts...)
}

// TestTheNodeThatIsFoundIsTheOneThatIsUsed (D-ROLE-7): the local document may change during a request.
func TestTheNodeThatIsFoundIsTheOneThatIsUsed(t *testing.T) {
	_, _, _, _ = terminalProject(t, &terminalDriver{venue: `{"shell":{},"access":["exec"]}`}, "venue")
	const others = "base: {source: {url: 'https://example.com/x'}}\nstore: {description: d, from: base}\n"
	file := filepath.Join(os.Getenv("CHARLY_CONFIG_HOME"), spec.UnifiedFileName)
	if err := os.WriteFile(file, []byte(others+"mine: {pod: {description: d, from: store}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pod := hostPlugin(t, "kind:pod")
	running(t, builtinCandy(t).Key, pickyKind{}, "kind:candy", "validate", "resolve")
	running(t, hostPlugin(t, "kind:source").Key, pickyKind{}, "kind:source", "validate", "resolve")
	running(t, pod.Key, changingKind{t: t, file: file, then: others + "mine: {description: d, from: store}\n"}, "kind:pod", "validate", "resolve")
	pod.Provide = []spec.Key{"kind:pod"}
	ctx, header := asking(t, pod, "kind:pod", "")
	if _, ex, err := hostVenue(ctx, opExec, "mine", header); err != nil || ex == nil {
		t.Errorf("the venue of the pod that was found: %v, %v", ex, err)
	}
	if _, _, err := hostVenue(ctx, opExec, "mine", header); err == nil || !strings.Contains(err.Error(), "which is no deployment") {
		t.Errorf("the next request finds a candy: %v", err)
	}
}

// TestAHostWithoutADriverSaysSo: nothing serves the driver of the deployment.
func TestAHostWithoutADriverSaysSo(t *testing.T) {
	plugin, ctx, _ := inTheVenueOf(t, "", "venue")
	builtinPlugins = schemaBuiltins()
	if _, _, _, err := plugin.RunCapture(ctx, "true"); err == nil || !strings.Contains(err.Error(), "the pod driver podman is served by no") {
		t.Error(err)
	}
}

// TestARequestWithoutAVenueIsRefusedByItsRow: a check of a deployment that is gone, one that observes none, and a call
// that core has not issued.
func TestARequestWithoutAVenueIsRefusedByItsRow(t *testing.T) {
	servedProject(t)
	look := servingPlugin{Key: "look@v1", Provide: []spec.Key{"verb:look"}}
	for _, row := range []string{"exec", "forward"} {
		for about, says := range map[string]string{
			"gone": row + ` of "gone": it is no node of the call`,
			"":     row + ": the request names no deployment",
		} {
			ctx, header := asking(t, look, "verb:look", about)
			if _, _, err := hostVenue(ctx, row, "", header); err == nil || !strings.Contains(err.Error(), says) {
				t.Errorf("%v, want it to say %q", err, says)
			}
		}
		if _, _, err := hostVenue(withHostCaller(t.Context(), look.Key), row, "web", []byte(`{"call_id":"unknown"}`)); err == nil || !strings.Contains(err.Error(), row+`: call "unknown" is not`) {
			t.Errorf("%s in an unknown call: %v", row, err)
		}
	}
}
