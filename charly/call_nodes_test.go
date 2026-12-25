package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// TestTheNodesOfACall (D-ROLE-7, D-PLUG-5): a request finds a node of the project first, then one of the local
// document as it stands, and outside a project the latter alone.
func TestTheNodesOfACall(t *testing.T) {
	project := inUse(t)
	file := documentHost(t, "mine: {description: here}\nweb: {description: of this host}\n")
	pickyCandies(t)
	const found, none = "found", "no node"
	inside, outside := &loadOutcome{project: project}, &loadOutcome{err: errors.Join(noProjectError{"/tmp"})}
	for _, c := range []struct {
		name  string
		in    *loadOutcome
		ref   spec.Ref
		local string // what the local document holds from here on
		want  string // found, none, or what the error says
		inIt  bool   // in the project
	}{
		{name: "a node of the project", in: inside, ref: "lib.base", want: found, inIt: true},
		{name: "one name in both", in: inside, ref: "web", want: found, inIt: true},
		{name: "a node of the local document", in: inside, ref: "mine", want: found},
		{name: "a node of neither", in: inside, ref: "nowhere", want: none, inIt: true},
		{name: "outside a project", in: outside, ref: "web", want: found},
		{name: "a node of neither, outside", in: outside, ref: "lib.base", want: none},
		{name: "a project that is not valid", in: &loadOutcome{err: errors.New("no")}, ref: "mine", want: "the project is not valid"},
		{name: "written since", in: inside, ref: "new", local: "new: {description: d}\n", want: found},
		{name: "taken out since", in: inside, ref: "mine", want: none, inIt: true},
		{name: "a local document that does not load", in: inside, ref: "mine", local: "mine: {desc: d}\n", want: "the local document does not load"},
		{name: "a node of the project beside it", in: inside, ref: "web", want: found, inIt: true},
	} {
		if c.local != "" {
			if err := os.WriteFile(file, []byte(c.local), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		outcome.Store(c.in)
		load, n, err := hostCoreCall{Context: t.Context()}.node("project", c.ref)
		if c.want != found && c.want != none {
			if status.Code(callerror.Answer(err)) != codes.FailedPrecondition || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: %v, want unmet: %s", c.name, err, c.want)
			}
			continue
		}
		if err != nil || (n != nil) != (c.want == found) || (load == project) != c.inIt {
			t.Errorf("%s: %v, %v, in the project %v; want %s", c.name, n, err, load == project, c.want)
		}
	}
}

// TestOutsideAProjectTheLocalDocumentAnswers (D-PLUG-5): `project` gives a node of it as its kind resolves it, and a
// name it does not have is refused with the nearest one.
func TestOutsideAProjectTheLocalDocumentAnswers(t *testing.T) {
	inUse(t)
	documentHost(t, "mine: {description: here}\n")
	pickyCandies(t)
	outcome.Store(&loadOutcome{err: noProjectError{"/tmp"}})
	ctx, header := asking(t, servingPlugin{Key: "demo@v1", Provide: []spec.Key{"subcommand:demo"}}, "subcommand:demo", "")
	out, err := hostProjectRow(ctx, []byte(`{"identity":"mine"}`), header)
	var got spec.Resolved
	if err != nil || json.Unmarshal(out, &got) != nil || got.Kind != "candy" || got.Value["picked"] != "mine" {
		t.Errorf("mine = %s, %v", out, err)
	}
	if out, err := hostProjectRow(ctx, []byte(`{"identity":"mina"}`), header); status.Code(err) != codes.PermissionDenied || !strings.Contains(err.Error(), `"mine"`) {
		t.Errorf("a name it does not have: %s, %v", out, err)
	}
}

// askingKind is a kind that asks core for a node, and for the state of one, while it validates.
type askingKind struct {
	pb.CharlyClient
	caller string
	said   []error
}

func (k *askingKind) Validate(_ context.Context, in *pb.ValidateInput, _ ...grpc.CallOption) (*pb.ValidateOutput, error) {
	ctx := withHostCaller(context.Background(), k.caller)
	_, err := hostProjectRow(ctx, []byte(`{"identity":"mine"}`), in.GetHeaderJson())
	call, served := servedCall(ctx, "get", in.GetHeaderJson())
	k.said = append(k.said, err, errors.Join(served, call.permit("get", spec.StorePermits["state"], "mine")))
	return &pb.ValidateOutput{Validate: []byte(`{"diagnostic":[]}`)}, nil
}

// TestAValidateFindsNoNode (D-ROLE-8): no node has a value for a plugin that serves a `validate`. It is told so at once,
// also when the document being validated is the one it would be found in.
func TestAValidateFindsNoNode(t *testing.T) {
	inUse(t)
	documentHost(t, "mine: {description: here}\n")
	candy := builtinCandy(t)
	kind := &askingKind{caller: candy.Key}
	knowCaller(t, servingPlugin{Key: candy.Key, Provide: []spec.Key{"kind:candy"}})
	running(t, candy.Key, kind, "kind:candy", "validate")
	if _, n, err := (hostCoreCall{Context: t.Context()}).node("project", "mine"); err != nil || n == nil {
		t.Fatalf("mine = %v, %v", n, err)
	}
	if len(kind.said) == 0 {
		t.Fatal("the kind was not asked")
	}
	for _, err := range kind.said {
		if err == nil || !strings.Contains(err.Error(), "while nodes are validated") {
			t.Errorf("a request made while validating: %v", err)
		}
	}
}

// TestAPluginReachesItsDeploymentsOfTheLocalDocument (D-ROLE-7): the state and the venue of a deployment written there
// are those of the plugin that serves its kind, and of no other.
func TestAPluginReachesItsDeploymentsOfTheLocalDocument(t *testing.T) {
	inUse(t)
	documentHost(t, "base: {source: {url: 'https://example.com/x'}}\nstore: {description: d, from: base}\nmine: {pod: {description: d, from: store}}\n")
	candy, pod := builtinCandy(t), hostPlugin(t, "kind:pod")
	running(t, candy.Key, pickyKind{}, "kind:candy", "validate")
	running(t, pod.Key, pickyKind{}, "kind:pod", "validate")
	running(t, hostPlugin(t, "kind:source").Key, pickyKind{}, "kind:source", "validate")
	for _, c := range []struct {
		caller servingPlugin
		key    string
		owned  map[spec.Ref]bool
	}{
		{pod, "kind:pod", map[spec.Ref]bool{"mine": true, "store": false, "web": false, "nowhere": false}},
		{candy, "kind:candy", map[spec.Ref]bool{"mine": false, "store": false}},
	} {
		c.caller.Provide = []spec.Key{spec.Key(c.key)}
		ctx, header := asking(t, c.caller, c.key, "")
		scope := hostCallScope(ctx, "get", header)
		for ref, owned := range c.owned {
			if scope.OwnsKind(ref) != owned {
				t.Errorf("%s: the state of %s is its own = %v", c.key, ref, !owned)
			}
			if _, _, err := hostExecCall(ctx, ref, header); (err == nil) != owned {
				t.Errorf("%s: exec in %s: %v", c.key, ref, err)
			}
		}
	}
}
