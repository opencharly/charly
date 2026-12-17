package main

import (
	"reflect"
	"strings"
	"testing"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
)

// uniform_api_gate_test.go — the F11 uniform-API gate over the released contract: the one
// plugin↔kernel surface is the Charly method table (D-PROTO-1, D-ROLE-1/2), whose rows are
// class-generic methods; no provider word may appear as a service method name, a
// ProvidedCapability field name or a host-builder kind. A provider word is data (the call
// header key), never API shape.

// genericConceptCollisions are class-generic names that legitimately coincide with a provider word.
var genericConceptCollisions = map[string]bool{
	"venue":    true,
	"validate": true,
	"resolve":  true,
	"migrate":  true,
	"check":    true,
	"build":    true,
	"status":   true,
	"log":      true,
	"capture":  true,
	"restore":  true,
	"grant":    true,
	"admit":    true,
	"activate": true,
	"bind":     true,
	"unbind":   true,
	"call":     true,
	"project":  true,
	"commit":   true,
	"audit":    true,
	"report":   true,
	"exec":     true,
	"get":      true,
	"put":      true,
	"run":      true,
	"steps":    true,
}

// buildProviderWordUniverse is the set of words that must NOT appear in the plugin↔kernel API
// surface: the registered providers' Reserved() words (non-subcommand) plus the contract's
// protocol verb words (spec.ProtocolVerbs), minus genericConceptCollisions.
func buildProviderWordUniverse() map[string]bool {
	u := map[string]bool{}
	add := func(w string) {
		if lw := strings.ToLower(w); lw != "" && !genericConceptCollisions[lw] {
			u[lw] = true
		}
	}
	for _, w := range spec.ProtocolVerbs {
		add(w)
	}
	for _, p := range providerRegistry.allProviders() {
		if p.Class() == ClassCommand {
			continue
		}
		add(p.Reserved())
	}
	return u
}

// structFieldNames returns the exported field names of a struct type.
func structFieldNames(t reflect.Type) []string {
	var out []string
	for i := 0; i < t.NumField(); i++ {
		out = append(out, t.Field(i).Name)
	}
	return out
}

// serviceMethodNames returns every RPC method name of a gRPC service (unary Methods + streaming Streams).
func serviceMethodNames(desc grpc.ServiceDesc) []string {
	out := make([]string, 0, len(desc.Methods)+len(desc.Streams))
	for _, m := range desc.Methods {
		out = append(out, m.MethodName)
	}
	for _, s := range desc.Streams {
		out = append(out, s.StreamName)
	}
	return out
}

// hostBuilderKinds returns the registered HostBuild kinds.
func hostBuilderKinds() []string {
	out := make([]string, 0, len(hostBuilders))
	for k := range hostBuilders {
		out = append(out, k)
	}
	return out
}

func TestNoSinglePluginAPISurface(t *testing.T) {
	universe := buildProviderWordUniverse()
	if len(universe) == 0 {
		t.Fatal("provider-word universe is empty — the scan would be vacuous")
	}
	scan := func(names []string) []string {
		var bad []string
		for _, n := range names {
			if universe[strings.ToLower(n)] {
				bad = append(bad, n)
			}
		}
		return bad
	}
	surfaces := []struct {
		name  string
		names []string
	}{
		{"Charly service method names", serviceMethodNames(pb.Charly_ServiceDesc)},
		{"ProvidedCapability field names", structFieldNames(reflect.TypeOf(pb.ProvidedCapability{}))},
		{"hostBuilders kinds", hostBuilderKinds()},
	}
	for _, s := range surfaces {
		if bad := scan(s.names); len(bad) > 0 {
			t.Errorf("uniform-API violation: %s contains provider word(s) %v — the surface must be class-generic", s.name, bad)
		}
	}
}
