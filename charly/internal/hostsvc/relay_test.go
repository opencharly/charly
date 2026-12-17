package hostsvc

import (
	"context"
	"encoding/json"
	"testing"

	pb "github.com/opencharly/spec/proto"
)

func TestRelayForwardsTheRowAndKey(t *testing.T) {
	var gotRow, gotKey string
	var gotPayload []byte
	s := &Server{Relay: func(_ context.Context, row, key string, payload, headerJSON []byte) ([]byte, error) {
		gotRow, gotKey, gotPayload = row, key, payload
		return []byte(`{"value":{"ok":true}}`), nil
	}}
	hdr, _ := json.Marshal(map[string]string{"call_id": "c1", "key": "kind:init"})
	out, err := s.Resolve(context.Background(), &pb.ResolveInput{Resolve: []byte(`{"identity":"kind:init","body":{}}`), HeaderJson: hdr})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if gotRow != "resolve" || gotKey != "kind:init" || string(gotPayload) != `{"identity":"kind:init","body":{}}` {
		t.Errorf("relay got row=%q key=%q payload=%q", gotRow, gotKey, gotPayload)
	}
	if string(out.GetResolve()) != `{"value":{"ok":true}}` {
		t.Errorf("reply not carried: %q", out.GetResolve())
	}
}

func TestRelayRefusesMissingHeaderKey(t *testing.T) {
	s := &Server{Relay: func(context.Context, string, string, []byte, []byte) ([]byte, error) { return nil, nil }}
	if _, err := s.Call(context.Background(), &pb.CallInput{Call: []byte(`{}`)}); err == nil {
		t.Fatal("a relay request with no call header was forwarded")
	}
	if _, err := s.Check(context.Background(), &pb.CheckInput{HeaderJson: []byte(`{}`)}); err == nil {
		t.Fatal("a relay request whose header names no key was forwarded")
	}
}

func TestRelayAbsentIsAnError(t *testing.T) {
	s := &Server{}
	hdr, _ := json.Marshal(map[string]string{"key": "kind:init"})
	if _, err := s.Resolve(context.Background(), &pb.ResolveInput{Resolve: []byte(`{}`), HeaderJson: hdr}); err == nil {
		t.Fatal("a host with no relay answered a resolve request")
	}
}
