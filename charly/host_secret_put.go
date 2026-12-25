package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/lock"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
	"github.com/opencharly/spec/storeroot"
)

const secretStore = "secret"

// hostPutSecret answers `put` of `secret`: it stores a value in the selected secret driver (D-SEC-1). The run of a
// command that lists the row replaces any value. A call about a deployment of its plugin's reaches only a secret that
// plugin made, or a name no secret has (D-ROLE-7).
func hostPutSecret(ctx context.Context, name spec.Name, value spec.Base64, headerJSON []byte) (digest spec.Digest, err error) {
	call, err := servedCall(ctx, "put secret", headerJSON)
	if err != nil {
		return "", err
	}
	if err := call.permitSecret(); err != nil {
		return "", err
	}
	data, err := base64.StdEncoding.Strict().DecodeString(string(value))
	if err != nil {
		return "", callerror.Errorf("invalid", "secret %q: its value is no base64", name)
	}
	ctx, end := call.within(ctx)
	defer end()
	driver, err := driverOf(ctx, secretStore)
	if err != nil {
		return "", fmt.Errorf("secret %q: %w", name, err)
	}
	release, err := lockSecrets(ctx)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, release()) }()
	if !call.authority().has("served_command", secretStore, "") {
		if err := call.mayReplace(ctx, driver, name); err != nil {
			return "", err
		}
	}
	payload, err := json.Marshal(spec.SecretWrite{Name: name, Value: value})
	if err != nil {
		return "", err
	}
	// The maker is recorded first: a value without one would be nobody's, and its plugin could not replace it.
	if err := recordSecretMaker(driver, name, call.pluginRepo()); err != nil {
		return "", err
	}
	if _, err := callProvider(ctx, driver, "write", "", payload); err != nil {
		return "", err
	}
	return spec.Digest(contentDigest(data)), nil
}

// permitSecret judges a request for the row `secret`. It names no deployment, so the one the call is about is meant.
func (c hostCoreCall) permitSecret() error {
	return c.permit(secretStore, spec.StorePermits[secretStore], spec.Ref(c.authority().Identity))
}

// mayReplace refuses a secret that the plugin of the call did not make.
func (c hostCoreCall) mayReplace(ctx context.Context, driver provider, name spec.Name) error {
	maker, err := secretMaker(driver, name)
	if err != nil || maker == c.pluginRepo() {
		return err
	}
	_, err = readSecretFrom(ctx, driver, name)
	var failed *callerror.Error
	switch {
	case err == nil:
		return callerror.Errorf("denied", "secret %q: plugin %s did not make it (D-ROLE-7)", name, c.Caller)
	case errors.As(err, &failed) && failed.Said.Code == "not_found":
		return nil
	}
	return err
}

// lockSecrets holds the secrets of this host, so that no other `put` comes between a check and the write it allows.
// A driver may wait for a person to unlock it, so the wait is as long as the request has.
func lockSecrets(ctx context.Context) (func() error, error) {
	state, err := storeroot.Dir(storeroot.RootState)
	if err != nil {
		return nil, err
	}
	wait := openDeadline
	if deadline, ok := ctx.Deadline(); ok {
		wait = time.Until(deadline)
	}
	release, err := lock.AcquireFileLockWithin(filepath.Join(state, "secret.lock"), true, wait)
	if err != nil {
		return nil, callerror.Errorf("unavailable", "secret: %s", err)
	}
	return release, nil
}

// secretMakers is the scope of core's own records of who made a secret, each under the secret's name. Each secret driver has names of its own (D-SEC-4).
func secretMakers(driver provider) *statestore.Scope {
	return &statestore.Scope{RecordPlugin: "core " + string(driver.key)}
}

func recordSecretMaker(driver provider, name spec.Name, maker string) error {
	store, err := hostStateStore()
	if err != nil {
		return err
	}
	put, err := json.Marshal(map[string]any{"key": name, "record": spec.Opaque{"maker": maker}})
	if err != nil {
		return err
	}
	_, err = store.ServePut(secretMakers(driver), &pb.PutInput{Put: put})
	return err
}

// secretMaker is the repository of the plugin that made a secret, empty when none did.
func secretMaker(driver provider, name spec.Name) (string, error) {
	store, err := hostStateStore()
	if err != nil {
		return "", err
	}
	get, err := json.Marshal(spec.StoreKeyWire{Record: name})
	if err != nil {
		return "", err
	}
	out, err := store.ServeGet(secretMakers(driver), &pb.GetInput{Get: get})
	var failed *callerror.Error
	if errors.As(err, &failed) && failed.Said.Code == "not_found" {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var made spec.StoreValueWire
	if err := json.Unmarshal(out.GetGet(), &made); err != nil {
		return "", err
	}
	if made.Record != nil {
		if maker, ok := (*made.Record)["maker"].(string); ok && maker != "" {
			return maker, nil
		}
	}
	return "", callerror.Errorf("internal", "secret %q: core's record of it names no plugin", name)
}

func contentDigest(data []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(data)) }
