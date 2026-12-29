package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/opencharly/charly/charly/internal/stage"
	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"
)

// stageHost is the receipt the stage sequencer of charly/internal/stage calls (D-ROLE-7, D-DEP-4): it calls one
// method of the owner of a key through the method table, keeps a deployment's state records (D-DEP-5), holds the
// deployment's lock and answers its ready checks (§16.5). It satisfies that package's Host interface.
type stageHost struct {
	ctx  context.Context // the call's context, carrying the locks the command holds
	call hostCoreCall
	load *loadedProject
	n    *linkedNode // the deployment node the request is about
}

// newStageHost is the receipt of the call ctx belongs to (D-PROTO-12), for the deployment node n of load (D-ROLE-7).
func newStageHost(ctx context.Context, call hostCoreCall, load *loadedProject, n *linkedNode) *stageHost {
	return &stageHost{ctx: withDeploymentLocks(ctx), call: call, load: load, n: n}
}

// ownerOfKey finds the plugin a call for key goes to. A kind key names the deployment's kind: the driver methods
// of its node go to the driver of its deployment (D-DRV-1, D-ROLE-7), those of a volume to that of the volume
// identity. Every other key goes to the plugin that serves it in the project of the node by — the capability type's for
// `bind` and `unbind` (D-CAP-4, D-REF-6, D-PLUG-5).
func (s *stageHost) ownerOfKey(key spec.Key, by, identity spec.Ref) (provider, error) {
	role, word, ok := strings.Cut(string(key), ":")
	if !ok || word == "" || strings.Contains(word, ":") {
		return provider{}, callerror.Errorf("invalid", "key %q is not <role>:<word> (D-ROLE-6)", key)
	}
	if key == stage.VolumeKey {
		return deploymentDriver(s.ctx, "volume", []spec.Ref{identity})
	}
	if ProviderClass(role) == ClassKind {
		records, subsystem := s.load.drivenBy(s.n)
		return deploymentDriver(s.ctx, subsystem, records)
	}
	owner, err := s.typeOwner(key, by)
	if err != nil {
		return provider{}, fmt.Errorf("%s: %w", key, err)
	}
	return providerIn(s.ctx, owner, ProviderClass(role), word)
}

// typeOwner is the plugin that serves key where a need or use is written: in the project of the node by, or in the local
// document, which no node is. A binding can outlive the node that wrote its need, and then the deployment's project says.
func (s *stageHost) typeOwner(key spec.Key, by spec.Ref) (servingPlugin, error) {
	if by == "" {
		host, err := s.load.host(s.load.local.file)
		if err != nil {
			return servingPlugin{}, err
		}
		return host.serving(key)
	}
	writes := s.load.named[by]
	if writes == nil {
		writes = s.n
	}
	return s.load.servingIn(writes.Project, key)
}

// Serves reports whether the owner of key serves method: an optional method is never called (D-ROLE-1).
func (s *stageHost) Serves(key spec.Key, by spec.Ref, method string) (bool, error) {
	prov, err := s.ownerOfKey(key, by, s.load.refs[s.n])
	return err == nil && prov.serves(method), err
}

// Apply judges the bindings of d by the rows of the drivers of the deployments (D-CAP-9, D-VAL-32).
func (s *stageHost) Apply(ctx context.Context, d *stage.Deployment) error {
	return s.load.applied(ctx, s.n, d)
}

// Call sends one method of key, about a deployment, with its derived input, and answers its output. Input and
// answer are held to the method table definitions (callProvider, D-PROTO-6).
func (s *stageHost) Call(ctx context.Context, key spec.Key, by spec.Ref, method string, identity spec.Ref, input any) (json.RawMessage, error) {
	prov, err := s.ownerOfKey(key, by, identity)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", key, method, err)
	}
	out, err := callProvider(ctx, prov, method, identity, raw)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", key, method, err)
	}
	return json.RawMessage(out), nil
}

// Arms is Call for a streaming row — `realize`, `capture` and `restore`: each arm of the driver's #Stream goes to
// send as it comes (D-PROTO-10), and the answer is the row's output.
func (s *stageHost) Arms(ctx context.Context, key spec.Key, method string, identity spec.Ref, input any, send func(arm []byte) error) (json.RawMessage, error) {
	prov, err := s.ownerOfKey(key, identity, identity)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", key, method, err)
	}
	out, err := callProviderStream(ctx, prov, method, identity, raw, send)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", key, method, err)
	}
	return json.RawMessage(out), nil
}

// Lock takes the deployment's lock for the command the call belongs to, or answers the release that already holds
// it (D-DEP-4: one lock for the whole command, never a second one).
func (s *stageHost) Lock(identity spec.Ref) (func() error, error) {
	_, release, err := holdDeployment(s.ctx, identity)
	if err != nil {
		return nil, err
	}
	return release, nil
}

// Await takes the lock of a volume for one realization and waits for whoever holds it (D-VOL-4).
func (s *stageHost) Await(identity spec.Ref) (func() error, error) {
	return holdVolume(s.ctx, identity)
}

// Extend adds the leases of the granted items to those of the deployment, right after grant and before admit
// (D-HW-12).
func (s *stageHost) Extend(ctx context.Context, identity spec.Ref, items []spec.GrantItem) (bool, error) {
	return s.extendLeases(ctx, identity, items)
}

// Claim records the leases of the items as those of the deployment (D-HW-12).
func (s *stageHost) Claim(ctx context.Context, identity spec.Ref, items []spec.GrantItem) error {
	return s.claimLeases(ctx, identity, items)
}

// End drops the leases of the deployment (D-HW-12).
func (s *stageHost) End(_ context.Context, identity spec.Ref) error {
	return s.endLeases(identity)
}

// Ready runs the node's ready checks (§16.5): a node with none is ready, and a node with one needs core's check
// runner, which core does not have yet.
func (s *stageHost) Ready(ctx context.Context, identity spec.Ref, _ spec.VenueOutput) error {
	n := s.load.named[identity]
	if n == nil {
		return callerror.Errorf("unmet", "ready: %q is no node of the load", identity)
	}
	value, err := s.load.resolveNode(ctx, n)
	if err != nil {
		return fmt.Errorf("ready: %s: %w", identity, err)
	}
	checks, err := readyChecks(value.Value)
	if err != nil {
		return fmt.Errorf("ready: %s: %w", identity, err)
	}
	if len(checks) == 0 {
		return nil
	}
	return callerror.Errorf("unavailable", "ready: %s has %d ready check(s), and core runs no check yet", identity, len(checks))
}

// readyChecks are the node's checks of phase `ready` in its resolved value (D-DEP-10: the resolved value carries
// under `step` the checks of its stack, each a #ResolvedCheck with its phase written out, D-CANDY-9).
func readyChecks(value spec.Opaque) ([]spec.ResolvedCheck, error) {
	raw, ok := value["step"]
	if !ok || raw == nil {
		return nil, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("its step: %w", err)
	}
	var steps []spec.ResolvedCheck
	if err := json.Unmarshal(data, &steps); err != nil {
		return nil, fmt.Errorf("its step: %w", err)
	}
	out := []spec.ResolvedCheck{}
	for _, check := range steps {
		if check.Step.Phase == "ready" {
			out = append(out, check)
		}
	}
	return out, nil
}

// Record keeps one state record of a deployment (D-DEP-5).
func (s *stageHost) Record(identity spec.Ref, name spec.Name, value any) error {
	store, err := hostStateStore()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("%s: record %s: %w", identity, name, err)
	}
	var opaque spec.Opaque
	if err := json.Unmarshal(raw, &opaque); err != nil {
		return fmt.Errorf("%s: record %s: %w", identity, name, err)
	}
	if _, err := store.Put(spec.StateKey{Identity: identity, Name: name}, opaque); err != nil {
		return fmt.Errorf("%s: record %s: %w", identity, name, err)
	}
	return nil
}

// Recorded reads one state record of a deployment into into, and answers false where none is kept.
func (s *stageHost) Recorded(identity spec.Ref, name spec.Name, into any) (bool, error) {
	return recorded(identity, name, into)
}

// recorded is Recorded for a reader without a receipt.
func recorded(identity spec.Ref, name spec.Name, into any) (bool, error) {
	store, err := hostStateStore()
	if err != nil {
		return false, err
	}
	opaque, err := store.Get(spec.StateKey{Identity: identity, Name: name})
	if errors.Is(err, statestore.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("%s: record %s: %w", identity, name, err)
	}
	raw, err := json.Marshal(opaque)
	if err != nil {
		return false, fmt.Errorf("%s: record %s: %w", identity, name, err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return false, fmt.Errorf("%s: record %s: %w", identity, name, err)
	}
	return true, nil
}
