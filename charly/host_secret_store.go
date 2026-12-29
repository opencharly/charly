package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/climodel"
	"github.com/opencharly/spec/spec"
)

const secretStore = "secret"

// hostPutSecret answers `put` of `secret`: it stores a value in the selected secret driver (D-SEC-1), under a name that
// has none. A name that has one is a `conflict`, and nothing is written (D-SEC-4).
func hostPutSecret(ctx context.Context, name spec.Name, value spec.Base64, headerJSON []byte) (spec.Digest, error) {
	data, err := base64.StdEncoding.Strict().DecodeString(string(value))
	if err != nil {
		return "", callerror.Errorf("invalid", "secret %q: its value is no base64", name)
	}
	err = changeSecret(ctx, "put secret", name, headerJSON, func(ctx context.Context, driver provider) error {
		switch _, err := readSecretFrom(ctx, driver, name); {
		case err == nil:
			return callerror.Errorf("conflict", "secret %q: the driver %s has a value for it, which a `put` does not replace (D-SEC-4)", name, driver.key)
		case !isNotFound(err):
			return err
		}
		payload, err := json.Marshal(spec.SecretWrite{Name: name, Value: value})
		if err != nil {
			return err
		}
		_, err = callProvider(ctx, driver, "write", "", payload)
		return err
	})
	if err != nil {
		return "", err
	}
	return spec.Digest(contentDigest(data)), nil
}

// hostDeleteSecret answers `delete` of `secret` (D-PROTO-20).
func hostDeleteSecret(ctx context.Context, name spec.Name, headerJSON []byte) error {
	return changeSecret(ctx, "delete secret", name, headerJSON, func(ctx context.Context, driver provider) error {
		payload, err := json.Marshal(spec.SecretKey{Name: name})
		if err != nil {
			return err
		}
		_, err = callProvider(ctx, driver, "erase", "", payload)
		return err
	})
}

// hostListSecrets answers `list` of `secret` (D-PROTO-20): the names of all secrets the selected driver keeps for
// charly.
func hostListSecrets(ctx context.Context, headerJSON []byte) ([]spec.Name, error) {
	call, err := servedCall(ctx, "list secret", headerJSON)
	if err != nil {
		return nil, err
	}
	ctx, end := call.within(ctx)
	defer end()
	driver, err := driverOf(ctx, secretStore)
	if err != nil {
		return nil, fmt.Errorf("list secret: %w", err)
	}
	reply, err := callProvider(ctx, driver, "enumerate", "", []byte(`{}`))
	if err != nil {
		return nil, err
	}
	var held spec.NameList
	if err := climodel.DecodeReceivedJSON("#NameList", reply, &held); err != nil {
		return nil, callerror.Errorf("invalid", "list secret: the driver's answer: %v", err)
	}
	slices.Sort(held.Name)
	return held.Name, nil
}

// changeSecret runs change on a secret of the selected driver while no other `put` or `delete` runs (D-SEC-4).
func changeSecret(ctx context.Context, row string, name spec.Name, headerJSON []byte, change func(ctx context.Context, driver provider) error) (err error) {
	call, err := servedCall(ctx, row, headerJSON)
	if err != nil {
		return err
	}
	ctx, end := call.within(ctx)
	defer end()
	driver, err := driverOf(ctx, secretStore)
	if err != nil {
		return fmt.Errorf("secret %q: %w", name, err)
	}
	release, err := lockSecrets(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, release()) }()
	return change(ctx, driver)
}

func isNotFound(err error) bool {
	var failed *callerror.Error
	return errors.As(err, &failed) && failed.Said.Code == "not_found"
}

// lockSecrets holds the secrets of this host, so that no other `put` comes between a check and the write it allows.
// A driver may wait for a person to unlock it, so the wait is as long as the request has.
func lockSecrets(ctx context.Context) (func() error, error) { return lockHost(ctx, "secret") }

func contentDigest(data []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(data)) }
