package main

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/spec/spec"
)

// placed asks core for the place of a host path.
func placed(ctx context.Context, host interface {
	Get(context.Context, spec.StoreKeyWire) (spec.StoreValueWire, error)
}, path spec.HostPath) (spec.Directory, error) {
	value, err := host.Get(ctx, spec.StoreKeyWire{HostPath: path})
	return value.HostPath, err
}

// TestAPluginFindsAHostPathByAskingCore (D-PROTO-24): each root stands for its place on this host, the one a
// CHARLY_ variable moved it to included, whether something is there or not.
func TestAPluginFindsAHostPathByAskingCore(t *testing.T) {
	host, ctx := askingIn(t, map[string]string{"charly.yml": "repo: acme/shop\n"})
	for name, value := range map[string]string{
		"HOME": "/home/ann", "XDG_CONFIG_HOME": "", "XDG_DATA_HOME": "/srv/data", "XDG_STATE_HOME": "", "XDG_CACHE_HOME": "",
		"XDG_RUNTIME_DIR": "/run/user/7", "CHARLY_CONFIG_HOME": "", "CHARLY_DATA_HOME": "", "CHARLY_STATE_HOME": "/srv/state",
		"CHARLY_CACHE_HOME": "", "CHARLY_CACHE_DIR": "", "CHARLY_RUNTIME_DIR": "",
	} {
		t.Setenv(name, value)
	}
	for path, want := range map[spec.HostPath]spec.Directory{
		"/etc/shop":                "/etc/shop",
		"~/shop":                   "/home/ann/shop",
		"$CHARLY_CONFIG_HOME/shop": "/home/ann/.config/charly/shop",
		"$CHARLY_DATA_HOME":        "/srv/data/charly",
		"$CHARLY_STATE_HOME/shop":  "/srv/state/shop",
		"$CHARLY_CACHE_HOME/shop":  "/home/ann/.cache/charly/shop",
		"$CHARLY_RUNTIME_DIR/shop": "/run/user/7/charly/shop",
		"$XDG_CONFIG_HOME/shop":    "/home/ann/.config/shop",
		"$XDG_DATA_HOME/shop":      "/srv/data/shop",
		"$XDG_STATE_HOME/shop":     "/home/ann/.local/state/shop",
		"$XDG_CACHE_HOME/shop":     "/home/ann/.cache/shop",
		"$XDG_RUNTIME_DIR":         "/run/user/7",
	} {
		if got, err := placed(ctx, host, path); err != nil || got != want {
			t.Errorf("%s: %q, %v, want %s", path, got, err, want)
		}
	}
	for _, path := range []spec.HostPath{"shop", "$HOME/shop", "~ann/shop"} {
		if got, err := placed(ctx, host, path); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %q, %v", path, got, err)
		}
	}
	t.Setenv("HOME", "")
	got, err := placed(ctx, host, "~/shop")
	if status.Code(err) != codes.Unavailable || !strings.Contains(err.Error(), "~/shop has no root on this host") {
		t.Errorf("%q, %v", got, err)
	}
}

// TestEveryCallMayAskForTheHostPath: of a driver too, and none that core did not make (D-ROLE-7).
func TestEveryCallMayAskForTheHostPath(t *testing.T) {
	host, _ := askingIn(t, map[string]string{"charly.yml": "repo: acme/shop\n"})
	knowCaller(t, servingPlugin{Key: "plugin-asker", Provide: []spec.Key{"driver:shelf"}})
	driven := strings.Repeat("d", 32)
	recordCoreCall(driven, hostCoreCall{Key: "driver:shelf", Method: "realize", Context: inTheProject(t)})
	t.Cleanup(func() { forgetCoreCall(driven) })
	if got, err := placed(calledAs(driven), host, "/etc/shop"); err != nil || got != "/etc/shop" {
		t.Errorf("%q, %v", got, err)
	}
	for _, call := range []string{otherCall, madeUpCall} {
		if got, err := placed(calledAs(call), host, "/etc/shop"); status.Code(err) != codes.PermissionDenied {
			t.Errorf("the call %s: %q, %v", call, got, err)
		}
	}
}
