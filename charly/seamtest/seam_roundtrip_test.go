package seamtest

// seam_roundtrip_test.go — the byte-proof harness for the render-service seam. Unlike the sdk's
// deploykit tests (canned replies, proving CompileServiceSteps' own request-marshal/reply-decode
// plumbing in isolation), this harness wires REAL compiled-in providers — candy/plugin-init's
// initkind.NewProvider() and candy/plugin-egress's egress.NewProvider() — so
// deploykit.CompileServiceSteps drives the ACTUAL template render and the ACTUAL egress-schema
// validation, byte-identical to what the running charly binary produces. It lives here because
// this repository composes those providers; it is the coverage that catches a real template or
// schema regression, which the sdk's canned replies cannot.

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/opencharly/sdk/rawbody"
	"testing"

	"google.golang.org/grpc"

	egress "github.com/opencharly/plugin-egress/candy/plugin-egress"
	initkind "github.com/opencharly/plugin-init/candy/plugin-init"
	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/deploykit"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// fixtureSystemdInit builds a realistic (not production-authored, but schema-faithful) systemd
// #InitServiceSchema — a Go text/template exercising the SAME funcs (systemdRestart, join) and
// context fields (Name/Exec/EnvList/Restart/After/WantedBy) a real systemd inits: block's
// service_template would, so renderInitTemplate's REAL execution path is exercised, not a stub.
func fixtureSystemdInit() *spec.ResolvedInit {
	schema := &spec.InitServiceSchema{
		ServiceTemplate: `[Unit]
Description={{.Name}} ({{.Candy}})
{{range .After}}After={{.}}
{{end}}
[Service]
ExecStart={{.Exec}}
Restart={{systemdRestart .Restart}}
{{range .EnvList}}Environment={{.Key}}={{.Value}}
{{end}}WorkingDirectory={{.WorkingDirectory}}

[Install]
WantedBy={{join .WantedBy " "}}
`,
		UnitPathTemplate: `/etc/systemd/system/charly-{{.Name}}.service`,
		SupportsPackaged: true,
	}
	initDef := spec.Init{Model: "systemd", ManagementTool: "systemd", ServiceSchema: schema}
	raw, err := json.Marshal(initDef)
	if err != nil {
		panic("fixtureSystemdInit: marshal: " + err.Error())
	}
	return &spec.ResolvedInit{
		Model:          "systemd",
		ManagementTool: "systemd",
		ServiceSchema:  schema,
		Raw:            raw,
	}
}

// realProviderExecutorClient routes InvokeProvider traffic to REAL, freshly-constructed
// candy/plugin-init and candy/plugin-egress providers (compiled-in placement's exact class:word
// pairing — "kind"/"init" and "verb"/"egress"), reproducing charly core's own
// providerRegistry.resolve+Invoke dispatch without linking charly core itself (import-purity: no
// production sdk/deploykit code may import a candy — this is a _test.go-only exception).
type realProviderExecutorClient struct {
	pb.ExecutorServiceClient
	initProvider   pb.ProviderServer
	egressProvider pb.ProviderServer
}

func newRealProviderExecutorClient() *realProviderExecutorClient {
	return &realProviderExecutorClient{
		initProvider:   initkind.NewProvider(),
		egressProvider: egress.NewProvider(),
	}
}

// InvokeProvider serves kind:init's OpResolve and verb:egress's OpValidate — the two direct
// peer-dispatch calls renderSeamCaller.renderService makes — each routed to a REAL provider
// instance, not a canned reply.
func (c *realProviderExecutorClient) InvokeProvider(ctx context.Context, in *pb.InvokeProviderRequest, _ ...grpc.CallOption) (*pb.InvokeReply, error) {
	var prov pb.ProviderServer
	switch {
	case in.GetClass() == "kind" && in.GetReserved() == "init":
		prov = c.initProvider
	case in.GetClass() == "verb" && in.GetReserved() == "egress":
		prov = c.egressProvider
	default:
		return nil, fmt.Errorf("realProviderExecutorClient: unexpected InvokeProvider(%s,%s)", in.GetClass(), in.GetReserved())
	}
	return prov.Invoke(ctx, &pb.InvokeRequest{
		Reserved: in.GetReserved(), Op: in.GetOp(), ParamsJson: in.GetParamsJson(), Class: in.GetClass(),
	})
}

// TestCompileServiceSteps_RealRenderRoundTrip is the byte-proof: a custom (non-packaged)
// systemd service: entry, compiled with a REAL init-render + REAL egress-validate round trip (no
// canned replies) via renderServiceViaSeam -> renderSeamCaller.renderService -> two direct
// InvokeProvider calls. See the file header for the pre/post-cutover byte-compare record.
func TestCompileServiceSteps_RealRenderRoundTrip(t *testing.T) {
	client := newRealProviderExecutorClient()
	ctx, ex := context.Background(), sdk.NewInProcExecutor(client)

	layer := testCandy("myapp", spec.CandyModel{Service: rawbody.Encode([]spec.ServiceEntry{
		{
			Name: "worker", Exec: "/usr/bin/myapp-worker --config /etc/myapp/config.yaml",
			Env:     map[string]string{"MYAPP_MODE": "production"},
			Restart: "always", Enable: true, Scope: "system",
		},
	}, "service")}, spec.CandyView{})
	img := testServiceImg("fedora:43", "fedora")

	steps, err := deploykit.CompileServiceSteps(ctx, ex, layer, img, deploykit.HostContext{
		MachineVenue:   true,
		ActiveInitName: "systemd",
		ActiveInit:     fixtureSystemdInit(),
	})
	if err != nil {
		t.Fatalf("deploykit.CompileServiceSteps: %v", err)
	}
	if len(steps) != 1 {
		t.Fatalf("len(steps) = %d, want 1; got %#v", len(steps), steps)
	}
	sc, ok := steps[0].(*deploykit.ServiceCustomStep)
	if !ok {
		t.Fatalf("steps[0] = %#v, want *deploykit.ServiceCustomStep", steps[0])
	}

	const wantUnitPath = "/etc/systemd/system/charly-charly-myapp-worker.service"
	if sc.UnitPath != wantUnitPath {
		t.Errorf("UnitPath =\n%s\nwant\n%s", sc.UnitPath, wantUnitPath)
	}
	// The golden unit text: a divergence here is a real rendering regression, not test drift.
	const wantUnitText = `[Unit]
Description=charly-myapp-worker (myapp)

[Service]
ExecStart=/usr/bin/myapp-worker --config /etc/myapp/config.yaml
Restart=always
Environment=MYAPP_MODE=production
WorkingDirectory=

[Install]
WantedBy=
`
	if sc.UnitText != wantUnitText {
		t.Errorf("UnitText =\n%s\nwant\n%s", sc.UnitText, wantUnitText)
	}
}

// TestCompileServiceSteps_RealRenderRoundTrip_CheckLocalCoverageFixture mirrors the EXACT
// candy/check-local-layer service: entry shape — the fixture check-local-vm's live bed
// exercises this shape for real, over the guest's target:local deploy-compile. Same real-provider round trip as the test above, a different
// (simpler — no env, no explicit working_directory, restart:always) service shape, proving
// the render+egress-validate sequence handles it byte-for-byte the same way.
func TestCompileServiceSteps_RealRenderRoundTrip_CheckLocalCoverageFixture(t *testing.T) {
	client := newRealProviderExecutorClient()
	ctx, ex := context.Background(), sdk.NewInProcExecutor(client)

	layer := testCandy("check-local-layer", spec.CandyModel{Service: rawbody.Encode([]spec.ServiceEntry{
		{
			Name:    "check-local-marker-daemon",
			Exec:    `/bin/sh -c "echo 'check-local-service v1' > /etc/check-local-service-marker; exec sleep infinity"`,
			Restart: "always", Enable: true, Scope: "system",
		},
	}, "service")}, spec.CandyView{})
	img := testServiceImg("arch")

	steps, err := deploykit.CompileServiceSteps(ctx, ex, layer, img, deploykit.HostContext{
		MachineVenue:   true,
		ActiveInitName: "systemd",
		ActiveInit:     fixtureSystemdInit(),
	})
	if err != nil {
		t.Fatalf("deploykit.CompileServiceSteps: %v", err)
	}
	if len(steps) != 1 {
		t.Fatalf("len(steps) = %d, want 1; got %#v", len(steps), steps)
	}
	sc, ok := steps[0].(*deploykit.ServiceCustomStep)
	if !ok {
		t.Fatalf("steps[0] = %#v, want *deploykit.ServiceCustomStep", steps[0])
	}

	const wantUnitPath = "/etc/systemd/system/charly-charly-check-local-layer-check-local-marker-daemon.service"
	if sc.UnitPath != wantUnitPath {
		t.Errorf("UnitPath =\n%s\nwant\n%s", sc.UnitPath, wantUnitPath)
	}
	const wantUnitText = `[Unit]
Description=charly-check-local-layer-check-local-marker-daemon (check-local-layer)

[Service]
ExecStart=/bin/sh -c "echo 'check-local-service v1' > /etc/check-local-service-marker; exec sleep infinity"
Restart=always
WorkingDirectory=

[Install]
WantedBy=
`
	if sc.UnitText != wantUnitText {
		t.Errorf("UnitText =\n%s\nwant\n%s", sc.UnitText, wantUnitText)
	}
}
