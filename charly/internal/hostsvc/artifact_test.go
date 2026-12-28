package hostsvc

import (
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/opencharly/spec/proto"
)

// TestAServerWithoutArtifactsSaysSo: a plugin that asks for the store `artifact` of such a host is told so.
func TestAServerWithoutArtifactsSaysSo(t *testing.T) {
	header := []byte(aHeader)
	_, got := (&Server{}).Get(t.Context(), &pb.GetInput{Get: []byte(`{"artifact":"sha256:` + strings.Repeat("0", 64) + `"}`), HeaderJson: header})
	_, put := (&Server{}).Put(t.Context(), &pb.PutInput{Put: []byte(`{"artifact":"/a"}`), HeaderJson: header})
	for row, err := range map[string]error{"get": got, "put": put} {
		if status.Code(err) != codes.Unavailable {
			t.Errorf("%s: %v", row, err)
		}
	}
}
