package main

import (
	"context"
	"embed"
	"encoding/json"

	"github.com/opencharly/sdk"
	"github.com/opencharly/spec/ops"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/transport"
)

type probe struct{ pb.UnimplementedProviderServer }

func (probe) Invoke(_ context.Context, req *pb.InvokeRequest) (*pb.InvokeReply, error) {
	var p struct {
		PluginInput map[string]string `json:"plugin_input"`
	}
	if err := json.Unmarshal(req.GetParamsJson(), &p); err != nil {
		return nil, err
	}
	return ops.ResultJSON("pass", p.PluginInput["marker"])
}

//go:embed schema/*.cue
var schema embed.FS

func main() {
	meta := sdk.NewMeta([]sdk.ProvidedCapability{{Class: "verb", Word: "externalprobe", InputDef: "#ExternalprobeInput"}}, schema)
	transport.Serve(probe{}, meta)
}
