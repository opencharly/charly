package main

import (
	"context"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// sayingKind is a kind whose `validate` answers with what it is given.
type sayingKind struct {
	pb.UnimplementedCharlyServer
	says string
}

func (k sayingKind) Validate(context.Context, *pb.ValidateInput) (*pb.ValidateOutput, error) {
	return &pb.ValidateOutput{Validate: []byte(k.says)}, nil
}

// TestAMessageTheTableRefusesFailsTheCall, whichever side wrote it (D-PROTO-6). An answer whose only field is
// misspelled would otherwise read as one that finds nothing wrong.
func TestAMessageTheTableRefusesFailsTheCall(t *testing.T) {
	const asked = `{"identity":"web","body":{},"reference":{},"repo_root":"/p","node":{},"stack":{}}`
	const said = `{"diagnostic":[{"severity":"error","message":"broken"}]}`
	for name, c := range map[string]struct{ asked, said, want string }{
		"right":              {asked, said, ""},
		"a misspelled field": {asked, strings.Replace(said, "diagnostic", "diagnostics", 1), "its answer: invalid: method.validate.output: diagnostics: field not allowed"},
		"a missing field":    {asked, `{"diagnostic":[{"severity":"error"}]}`, "message: field is required but not present"},
		"no answer":          {asked, ``, "its answer: invalid"},
		"a wrong request":    {strings.Replace(asked, "identity", "name", 1), said, "its request: invalid"},
	} {
		key := spec.Key("kind:thing")
		served := provider{&pluginInstance{client: overSocket(t, sayingKind{says: c.said}), methods: map[spec.Key][]spec.Word{key: {opValidate}}}, "p@v1", key}
		var calls sync.WaitGroup
		for range 4 { // a plugin is asked about several nodes at once
			calls.Go(func() {
				raw, err := callProvider(t.Context(), served, opValidate, "web", []byte(c.asked))
				if c.want == "" && (err != nil || string(raw) != c.said) {
					t.Errorf("%s: %s, %v", name, raw, err)
				}
				if c.want != "" && (status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), c.want)) {
					t.Errorf("%s: %v; want %q", name, err, c.want)
				}
			})
		}
		calls.Wait()
	}
}
