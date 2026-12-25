package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/climodel"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// headerClient records the header of the resolve row it answers, and the deadline of its context.
type headerClient struct {
	pb.CharlyClient
	header   spec.CallHeader
	deadline time.Time
	bounded  bool
	answer   error // of core, to a request the plugin makes for the call
}

func (c *headerClient) Resolve(ctx context.Context, in *pb.ResolveInput, _ ...grpc.CallOption) (*pb.ResolveOutput, error) {
	c.deadline, c.bounded = ctx.Deadline()
	if err := json.Unmarshal(in.GetHeaderJson(), &c.header); err != nil {
		return nil, err
	}
	_, c.answer = authorizeHostRow(withHostCaller(ctx, "plugin-web"), "call", "api:build", in.GetHeaderJson(), nil)
	return &pb.ResolveOutput{Resolve: []byte(`{"value":{},"digest":"` + aDigest + `"}`)}, nil
}

// resolving is a plugin that serves the resolve method of one key.
func resolving(client pb.CharlyClient, key spec.Key) provider {
	return provider{&pluginInstance{client: client, methods: map[spec.Key][]spec.Word{key: {opResolve}}}, "plugin-web@v1", key}
}

func sendResolve(t *testing.T, ctx context.Context) *headerClient {
	t.Helper()
	c := &headerClient{}
	if _, err := callProvider(ctx, resolving(c, "kind:web"), opResolve, "web", []byte(aNode)); err != nil {
		t.Fatalf("callProvider: %v", err)
	}
	return c
}

// TestCallHeaderIsTheContracts pins the header of a row core sends to #CallHeader (D-PROTO-6,
// D-PROTO-8, D-PROTO-12), with and without a deadline of the caller, and without a project (D-PLUG-5).
func TestCallHeaderIsTheContracts(t *testing.T) {
	setActiveProjectDigest("")
	bounded, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	for name, tc := range map[string]struct {
		ctx context.Context
		cap time.Duration
	}{
		"the caller's deadline": {bounded, 90 * time.Second},
		"no deadline":           {context.Background(), openDeadline},
	} {
		t.Run(name, func(t *testing.T) {
			c := sendResolve(t, tc.ctx)
			if err := climodel.ValidateGenerated("#CallHeader", c.header); err != nil {
				t.Fatalf("header %+v is not a #CallHeader: %v", c.header, err)
			}
			left, err := time.ParseDuration(string(c.header.Deadline))
			if err != nil || left <= 0 || left > tc.cap {
				t.Fatalf("deadline %q (%v), want a time left of at most %s", c.header.Deadline, err, tc.cap)
			}
			if !c.bounded || time.Until(c.deadline) > tc.cap {
				t.Fatalf("the call runs until %v (bounded %t), want the deadline its header names", c.deadline, c.bounded)
			}
		})
	}
}

// TestCallIDsAreUnique — two calls never share an id, so one call's permissions never serve another.
func TestCallIDsAreUnique(t *testing.T) {
	a, b := sendResolve(t, context.Background()), sendResolve(t, context.Background())
	if a.header.CallID == b.header.CallID {
		t.Fatalf("two calls share the id %s", a.header.CallID)
	}
}

// TestAnAPINeedsNoProject (D-PLUG-5, D-ROLE-7): the candy of the caller lists it, and that is all it needs.
func TestAnAPINeedsNoProject(t *testing.T) {
	setActiveProjectDigest("")
	for listed, code := range map[spec.Word]codes.Code{"build": codes.OK, "sign": codes.PermissionDenied} {
		knowCaller(t, servingPlugin{Key: "plugin-web", Provide: []spec.Key{"kind:web"}, APIs: []spec.Word{listed}})
		if err := sendResolve(t, t.Context()).answer; status.Code(callerror.Answer(err)) != code {
			t.Errorf("a call of the api build by a plugin that lists %s: %v, want %s", listed, err, code)
		}
	}
}

// TestACallGrantsNothingOnceItIsOver — its id is known to core while it lasts, and not after.
func TestACallGrantsNothingOnceItIsOver(t *testing.T) {
	c := sendResolve(t, context.Background())
	if _, known := hostCoreCallByID(string(c.header.CallID)); known {
		t.Error("core still answers for a call that is over")
	}
}

// TestAnInvalidKeyIsRefusedAtTheSource — a header its definition refuses is never sent.
func TestAnInvalidKeyIsRefusedAtTheSource(t *testing.T) {
	c := &headerClient{}
	_, err := callProvider(context.Background(), resolving(c, "loader:loader"), opResolve, "", []byte(`{}`))
	if err == nil || c.header.Key != "" {
		t.Fatalf("a call to %q was sent (%v), want it refused: loader is no role (D-ROLE-6)", c.header.Key, err)
	}
}
