package hostsvc

import (
	"context"
	"testing"

	pb "github.com/opencharly/spec/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type describingPlugin struct {
	pb.UnimplementedCharlyServer
}

func (describingPlugin) Describe(context.Context, *pb.Empty) (*pb.DescribeOutput, error) {
	return &pb.DescribeOutput{Describe: []byte(`{"module":"github.com/opencharly/plugin-box","method":{"subcommand":{"box":["run"]}}}`)}, nil
}

func TestDescribeIsAPluginHandshake(t *testing.T) {
	ctx := context.Background()
	if got, err := NewInProcClient(&Server{}).Describe(ctx, &pb.Empty{}); got != nil || status.Code(err) != codes.Unimplemented {
		t.Fatalf("host Describe = (%v, %v), want no plugin metadata", got, err)
	}
	peer := describingPlugin{}
	want, _ := peer.Describe(ctx, &pb.Empty{})
	got, err := NewInProcClient(peer).Describe(ctx, &pb.Empty{})
	if err != nil || string(got.GetDescribe()) != string(want.GetDescribe()) {
		t.Fatalf("plugin Describe = (%v, %v), want unchanged reply %v", got, err, want)
	}
}
