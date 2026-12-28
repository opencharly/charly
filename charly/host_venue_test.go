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
func inTheVenueOf(t *testing.T, venue string, rows []spec.Word, methods ...spec.Word) (*specexec.Executor, context.Context, *terminalDriver) {
	t.Helper()
	driver := &terminalDriver{venue: venue, started: make(chan struct{})}
	_, host, header, _ := terminalProject(t, driver, rows, methods...)
	var h spec.CallHeader
	if err := json.Unmarshal(header, &h); err != nil {
		t.Fatal(err)
	}
	ctx := specexec.ContextWithCallHeader(t.Context(), specexec.CallHeader{
		CallID: string(h.CallID), Key: string(h.Key), Deadline: string(h.Deadline), Grace: string(h.Grace), Project: string(h.Project),
	})
	return specexec.NewInProcExecutor(host, "app"), ctx, driver
}

// TestACommandRunsInTheVenueTheDriverGives (D-VENUE-5). The driver is asked each time, because a deployment that starts
// again may be somewhere else.
func TestACommandRunsInTheVenueTheDriverGives(t *testing.T) {
	plugin, ctx, driver := inTheVenueOf(t, `{"shell":{},"access":["exec","copy","log","forward"]}`, []spec.Word{"exec"}, "venue")
	for range 2 {
		if out, said, exit, err := plugin.RunCapture(ctx, "echo here; echo there >&2; exit 3"); out != "here\n" || said != "there\n" || exit != 3 || err != nil {
			t.Errorf("stdout %q, stderr %q, exit %d, error %v", out, said, exit, err)
		}
	}
	if driver.venueAsks != 2 || driver.venueFor != "app" {
		t.Errorf("the driver was asked %d times for two requests, the last time about %q", driver.venueAsks, driver.venueFor)
	}
}

// TestAVenueIsRefusedByItsReason: `exec` is held to what the driver serves and to what its venue does.
func TestAVenueIsRefusedByItsReason(t *testing.T) {
	exec := []spec.Word{"exec"}
	for name, c := range map[string]struct {
		venue   string
		rows    []spec.Word
		methods []spec.Word
		says    string
	}{
		"the plugin does not list exec":  {`{"shell":{},"access":["exec","forward"]}`, nil, []spec.Word{"venue"}, "denied: exec of \"app\": the call of subcommand:cp"},
		"the driver gives no venue":      {`{"shell":{},"access":["exec","forward"]}`, exec, []spec.Word{"copy"}, "unmet: exec of app: the driver driver:podman serves no venue row"},
		"the venue lacks the access":     {aVenue("copy"), exec, []spec.Word{"venue"}, "denied: exec of app: the venue container does not serve"},
		"nothing runs a command there":   {`{"kube":{"context":"c","namespace":"web"},"access":["exec","copy","log","forward"]}`, exec, []spec.Word{"venue"}, `unmet: exec of "app": venue kube: this arm defines no exec executor`},
		"the way to it lacks the access": {`{"shell":{},"via":{"shell":{},"access":["copy"]},"access":["exec"]}`, exec, []spec.Word{"venue"}, `unmet: exec of "app": venue shell does not serve exec`},
		"the answer is no venue at all":  {`{"access":["exec","forward"]}`, exec, []spec.Word{"venue"}, "invalid: method.venue.output"},
	} {
		t.Run(name, func(t *testing.T) {
			plugin, ctx, _ := inTheVenueOf(t, c.venue, c.rows, c.methods...)
			_, _, _, err := plugin.RunCapture(ctx, "true")
			if err == nil || !strings.Contains(err.Error(), c.says) {
				t.Errorf("exec: %v, want it to say %q", err, c.says)
			}
		})
	}
}

// TestWhatEndsAnExec (D-PROTO-8): the driver's answer is awaited no longer than the request and the call it is made for
// go on, and the command ends with that call.
func TestWhatEndsAnExec(t *testing.T) {
	for _, ends := range []string{"the request", "the call"} {
		driver := &terminalDriver{hangs: true, started: make(chan struct{})}
		_, _, header, id := terminalProject(t, driver, []spec.Word{"exec"}, "venue")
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
		if _, _, err := hostVenue(request, "app", header); err == nil || !strings.Contains(err.Error(), "canceled") {
			t.Errorf("%s ended while the driver was asked: %v", ends, err)
		}
	}

	driver := &terminalDriver{venue: `{"shell":{},"access":["exec"]}`}
	_, _, header, id := terminalProject(t, driver, []spec.Word{"exec"}, "venue")
	endCall := endable(id)
	command, _, err := hostVenue(withHostCaller(t.Context(), "user@v1"), "app", header)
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

// TestExecIsRefusedWhileANodeIsResolved (D-ROLE-8) by its own name.
func TestExecIsRefusedWhileANodeIsResolved(t *testing.T) {
	_, _, header, id := terminalProject(t, &terminalDriver{}, []spec.Word{"exec"}, "venue")
	call, _ := hostCoreCallByID(id)
	call.Context = context.WithValue(call.Context, resolvingKey{}, true)
	recordCoreCall(id, call)
	if _, _, err := hostVenue(withHostCaller(t.Context(), "user@v1"), "app", header); err == nil || !strings.Contains(err.Error(), "exec: a node is being resolved") {
		t.Error(err)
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

// TestTheNodeThatIsPermittedIsTheOneThatIsUsed (D-ROLE-7): the local document may change during a request.
func TestTheNodeThatIsPermittedIsTheOneThatIsUsed(t *testing.T) {
	_, _, _, _ = terminalProject(t, &terminalDriver{venue: `{"shell":{},"access":["exec"]}`}, nil, "venue")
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
	if _, ex, err := hostVenue(ctx, "mine", header); err != nil || ex == nil {
		t.Errorf("the venue of the pod that was permitted: %v, %v", ex, err)
	}
	if _, _, err := hostVenue(ctx, "mine", header); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Errorf("the next request finds a candy: %v", err)
	}
}

// TestAHostWithoutADriverSaysSo: nothing serves the driver of the deployment.
func TestAHostWithoutADriverSaysSo(t *testing.T) {
	plugin, ctx, _ := inTheVenueOf(t, "", []spec.Word{"exec"}, "venue")
	builtinPlugins = schemaBuiltins()
	if _, _, _, err := plugin.RunCapture(ctx, "true"); err == nil || !strings.Contains(err.Error(), "the pod driver podman is served by no") {
		t.Error(err)
	}
}

// TestACheckOfADeploymentThatIsGoneIsRefused: a check may work in the venue it observes, and there is none.
func TestACheckOfADeploymentThatIsGoneIsRefused(t *testing.T) {
	permitProject(t)
	ctx, header := asking(t, servingPlugin{Key: "look@v1", Provide: []spec.Key{"verb:look"}}, "verb:look", "gone")
	if _, _, err := hostVenue(ctx, "", header); err == nil || !strings.Contains(err.Error(), `exec of "gone": it is no node of the call`) {
		t.Error(err)
	}
}
