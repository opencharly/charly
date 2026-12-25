package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/lock"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
	"github.com/opencharly/spec/storeroot"
)

const secretStore = "secret"

// hostPutSecret answers `put` of `secret`: it stores a value in the selected secret driver (D-SEC-1).
func hostPutSecret(ctx context.Context, name spec.Name, value spec.Base64, headerJSON []byte) (spec.Digest, error) {
	data, err := base64.StdEncoding.Strict().DecodeString(string(value))
	if err != nil {
		return "", callerror.Errorf("invalid", "secret %q: its value is no base64", name)
	}
	err = changeSecret(ctx, "put secret", name, headerJSON, func(ctx context.Context, driver provider, maker string) error {
		payload, err := json.Marshal(spec.SecretWrite{Name: name, Value: value})
		if err != nil {
			return err
		}
		// The maker is recorded first: a value without one would be nobody's, and its plugin could not replace it.
		if err := recordSecretMaker(driver, name, maker); err != nil {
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
	return changeSecret(ctx, "delete secret", name, headerJSON, func(ctx context.Context, driver provider, _ string) error {
		payload, err := json.Marshal(spec.SecretKey{Name: name})
		if err != nil {
			return err
		}
		_, erased := callProvider(ctx, driver, "erase", "", payload)
		if erased != nil && !isNotFound(erased) {
			return erased
		}
		// No secret has the name now, so whoever stores one under it next is its maker.
		return errors.Join(erased, forgetSecretMaker(driver, name))
	})
}

// hostListSecrets answers `list` of `secret` (D-PROTO-20): the names of all secrets the selected driver keeps for
// charly, for the run of a command that lists the row and no other call (D-ROLE-7).
func hostListSecrets(ctx context.Context, headerJSON []byte) ([]spec.Name, error) {
	call, err := servedCall(ctx, "list secret", headerJSON)
	if err != nil {
		return nil, err
	}
	if !call.reachesEverySecret() {
		return nil, callerror.Errorf("denied", "list secret: call %s is no run of a command whose plugin lists `secret` under `host` (D-ROLE-7)", call.Key)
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
	if err := json.Unmarshal(reply, &held); err != nil {
		return nil, fmt.Errorf("list secret: the driver's answer: %w", err)
	}
	slices.Sort(held.Name)
	return held.Name, nil
}

// changeSecret runs change on a secret the call may store or delete. The run of a command that lists the row reaches
// every secret. A call about a deployment of its plugin's reaches only one that plugin made, or a name no secret has
// (D-ROLE-7).
func changeSecret(ctx context.Context, row string, name spec.Name, headerJSON []byte, change func(ctx context.Context, driver provider, maker string) error) (err error) {
	call, err := servedCall(ctx, row, headerJSON)
	if err != nil {
		return err
	}
	if err := call.permitSecret(); err != nil {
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
	if !call.reachesEverySecret() {
		if err := call.mayReplace(ctx, driver, name); err != nil {
			return err
		}
	}
	return change(ctx, driver, call.pluginRepo())
}

func (c hostCoreCall) reachesEverySecret() bool {
	return c.authority().has("served_command", secretStore, "")
}

func isNotFound(err error) bool {
	var failed *callerror.Error
	return errors.As(err, &failed) && failed.Said.Code == "not_found"
}

// permitSecret judges a request for the row `secret`. It names no deployment, so the one the call is about is meant.
func (c hostCoreCall) permitSecret() error {
	return c.permit(secretStore, spec.StorePermits[secretStore], spec.Ref(c.authority().Identity))
}

// mayReplace refuses a secret that the plugin of the call did not make, to replace and to delete.
func (c hostCoreCall) mayReplace(ctx context.Context, driver provider, name spec.Name) error {
	maker, err := secretMaker(driver, name)
	if err != nil || maker == c.pluginRepo() {
		return err
	}
	_, err = readSecretFrom(ctx, driver, name)
	switch {
	case err == nil:
		return callerror.Errorf("denied", "secret %q: plugin %s did not make it (D-ROLE-7)", name, c.Caller)
	case isNotFound(err):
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

func forgetSecretMaker(driver provider, name spec.Name) error {
	store, err := hostStateStore()
	if err != nil {
		return err
	}
	entry, err := json.Marshal(spec.DeleteInputWire{Record: name})
	if err != nil {
		return err
	}
	if _, err = store.ServeDelete(secretMakers(driver), &pb.DeleteInput{Delete: entry}); isNotFound(err) {
		return nil
	}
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
	if isNotFound(err) {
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
