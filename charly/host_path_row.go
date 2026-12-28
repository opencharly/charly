package main

import (
	"context"
	"path/filepath"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/hostenv"
	"github.com/opencharly/spec/spec"
)

// hostPathRow answers `get host_path`: the place of a host path on the host core runs on. A plugin starts without an
// environment, so it cannot find it by itself (D-PROTO-24).
func hostPathRow(ctx context.Context, path spec.HostPath, headerJSON []byte) (spec.Directory, error) {
	if _, err := servedCall(ctx, "get host_path", headerJSON); err != nil {
		return "", err
	}
	return onHost(path)
}

// onHost is the absolute path a host path stands for, by the resolver of the roots (D-STORE-13).
func onHost(path spec.HostPath) (spec.Directory, error) {
	place := hostenv.ExpandHostHome(string(path))
	if !filepath.IsAbs(place) {
		return "", callerror.Errorf("unavailable", "%s has no root on this host", path)
	}
	return spec.Directory(place), nil
}
