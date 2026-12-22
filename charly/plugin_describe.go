package main

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/climodel"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// readPluginDescription is the same handshake for a direct server and a
// connected client. Only the caller supplies the selected module and advertised keys.
func readPluginDescription(ctx context.Context, call func(context.Context, *pb.Empty) (*pb.DescribeOutput, error), module spec.Module, declared []spec.Key) (spec.DescribeOutput, error) {
	reply, err := call(ctx, &pb.Empty{})
	if err != nil {
		return spec.DescribeOutput{}, fmt.Errorf("plugin %q describe: %w", module, err)
	}
	return pluginDescription(reply, module, declared)
}

// pluginDescription validates the reply from either placement before any key
// can be registered. The module and keys come from the selected revision's
// candy, not from its process or from the project invoking it.
func pluginDescription(reply *pb.DescribeOutput, module spec.Module, declared []spec.Key) (spec.DescribeOutput, error) {
	desc, err := decodePluginDescription(reply, module)
	if err != nil {
		return spec.DescribeOutput{}, err
	}
	for _, key := range describedKeys(desc) {
		if !slices.Contains(declared, key) {
			role, word, _ := strings.Cut(string(key), ":")
			return spec.DescribeOutput{}, fmt.Errorf("plugin %q describe.method.%s.%s: key is not in the plugin candy", module, role, word)
		}
	}
	return desc, nil
}

func decodePluginDescription(reply *pb.DescribeOutput, module spec.Module) (spec.DescribeOutput, error) {
	desc, err := decodeDescription(reply)
	if err != nil {
		return spec.DescribeOutput{}, fmt.Errorf("plugin %q describe: %w", module, err)
	}
	if desc.Module != module {
		return spec.DescribeOutput{}, fmt.Errorf("plugin %q describe.module: got %q", module, desc.Module)
	}
	return desc, nil
}

func decodeDescription(reply *pb.DescribeOutput) (spec.DescribeOutput, error) {
	var desc spec.DescribeOutput
	if err := callerror.Received(nil, reply.GetErrorJson()); err != nil {
		return spec.DescribeOutput{}, err
	}
	if err := climodel.DecodeGeneratedJSON("#DescribeOutput", reply.GetDescribe(), &desc); err != nil {
		return spec.DescribeOutput{}, err
	}
	return desc, nil
}

// describedMethods is the methods of each key a plugin serves.
func describedMethods(desc spec.DescribeOutput) map[spec.Key][]spec.Word {
	methods := map[spec.Key][]spec.Word{}
	for role, words := range map[string]map[string][]spec.Word{
		"kind": desc.Method.Kind, "driver": desc.Method.Driver, "verb": desc.Method.Verb,
		"subcommand": desc.Method.Subcommand, "type": desc.Method.Type, "api": desc.Method.Api,
	} {
		for word, served := range words {
			methods[spec.Key(role+":"+word)] = served
		}
	}
	return methods
}

func describedKeys(desc spec.DescribeOutput) []spec.Key {
	return slices.Sorted(maps.Keys(describedMethods(desc)))
}
