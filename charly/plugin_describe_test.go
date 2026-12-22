package main

import (
	"strings"
	"testing"

	"github.com/opencharly/sdk"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

func TestPluginDescription(t *testing.T) {
	const module = spec.Module("github.com/opencharly/plugin-box")
	declared := []spec.Key{"subcommand:box"}
	var expected spec.DescribeOutput
	expected.Module = module
	expected.Method.Subcommand = map[string][]spec.Word{"box": {"run"}}
	reply, err := sdk.NewMeta(expected).Describe(t.Context(), &pb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := pluginDescription(reply, module, declared)
	if err != nil || len(got.Method.Subcommand["box"]) != 1 || got.Method.Subcommand["box"][0] != "run" {
		t.Fatalf("describe = %+v, %v", got, err)
	}

	fault := &pb.DescribeOutput{Describe: reply.GetDescribe(), ErrorJson: []byte(`{"code":"internal"}`)}
	if got, err := pluginDescription(fault, module, declared); err == nil || got.Module != "" {
		t.Fatalf("fault plus payload was admitted: %+v, %v", got, err)
	}

	for _, tc := range []struct{ name, raw, want string }{
		{"wrong-module", `{"module":"github.com/opencharly/plugin-check","method":{"subcommand":{"box":["run"]}}}`, "describe.module"},
		{"undeclared-word", `{"module":"github.com/opencharly/plugin-box","method":{"subcommand":{"check":["run"]}}}`, "describe.method.subcommand.check"},
		{"bad-method", `{"module":"github.com/opencharly/plugin-box","method":{"subcommand":{"box":["build"]}}}`, "method.subcommand.box"},
		{"retired-metadata", `{"module":"github.com/opencharly/plugin-box","method":{"subcommand":{"box":["run"]}},"schema_cue":"unexpected"}`, "schema_cue"},
		{"trailing", `{"module":"github.com/opencharly/plugin-box","method":{}} {}`, "trailing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := pluginDescription(&pb.DescribeOutput{Describe: []byte(tc.raw)}, module, declared)
			if err == nil || !strings.Contains(err.Error(), tc.want) || got.Module != "" {
				t.Fatalf("got %+v, %v; want rejection naming %s", got, err, tc.want)
			}
		})
	}
}
