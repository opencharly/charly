package main

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestMergeBoxConfig_BuildTunables relocated to sdk/loaderkit/merge_test.go
// alongside mergeBoxConfig (K1-proper — the merge half of the loader moved to loaderkit).

// TestResolveImage / TestResolveImageNotFound / TestResolveImageBuilders / TestCollectBoxEndpoints /
// TestFullTag / TestEnabledField / TestResolveImageDistroBaseChain / TestResolveImageBuildBaseChain
// moved to candy/plugin-build/box_resolve_test.go (#55 decoupling cone, Batch B) — each asserts
// buildkit.ResolveBox / ResolveAllBox / deploykit.CollectBoxEndpoints directly, zero charly coupling.

// TestResolveOpts_ShouldIncludeDisabled covers the scoping helper used by
// ResolveBox / ResolveAllBox / validateBoxDAG. The scope semantics
// matter for `charly box build <name> --include-disabled` so widening the
// working set doesn't surface unrelated disabled-image dep errors.
func TestResolveOpts_ShouldIncludeDisabled(t *testing.T) {
	cases := []struct {
		name string
		opts spec.ResolveOpts
		want map[string]bool // image-name → expected return
	}{
		{
			name: "default opts: never include",
			opts: spec.ResolveOpts{},
			want: map[string]bool{"foo": false, "bar": false},
		},
		{
			name: "global IncludeDisabled: include all",
			opts: spec.ResolveOpts{IncludeDisabled: true},
			want: map[string]bool{"foo": true, "bar": true},
		},
		{
			name: "scoped IncludeDisabled: only listed names",
			opts: spec.ResolveOpts{
				IncludeDisabled:      true,
				IncludeDisabledNames: map[string]bool{"foo": true},
			},
			want: map[string]bool{"foo": true, "bar": false},
		},
		{
			name: "scoped without IncludeDisabled flag: never include (flag is the gate)",
			opts: spec.ResolveOpts{
				IncludeDisabledNames: map[string]bool{"foo": true},
			},
			want: map[string]bool{"foo": false, "bar": false},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for image, want := range tc.want {
				if got := tc.opts.ShouldIncludeDisabled(image); got != want {
					t.Errorf("shouldIncludeDisabled(%q) = %v, want %v", image, got, want)
				}
			}
		})
	}
}
