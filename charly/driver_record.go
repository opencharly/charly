package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/statestore"

	"github.com/opencharly/charly/charly/internal/stage"
)

// driverWord is the word of the driver of a deployment of the subsystem whose records are those of records: the word
// recorded once it was realized, and until then, and once it is absent, the one the host selects (D-DRV-1). The first
// of records that charly ever realized decides.
func driverWord(ctx context.Context, subsystem string, records []spec.Ref) (string, error) {
	word, err := recordedWord(subsystem, records)
	if err != nil || word != "" {
		return word, err
	}
	_, word, err = selectedPlugin(ctx, subsystem)
	return word, err
}

// recordedWord is the driver word the records say, none where none says one.
func recordedWord(subsystem string, records []spec.Ref) (string, error) {
	for _, identity := range records {
		word, found, err := recordedDriver(subsystem, identity)
		if err != nil || word != "" {
			return word, err
		}
		if found {
			break
		}
	}
	return "", nil
}

// recordedDriver reads the driver record of identity: the word it names, none once the deployment is absent, and
// whether there is a record.
func recordedDriver(subsystem string, identity spec.Ref) (string, bool, error) {
	store, err := hostStateStore()
	if err != nil {
		return "", false, err
	}
	record, err := store.Get(spec.StateKey{Identity: identity, Name: stage.DriverRecord})
	if errors.Is(err, statestore.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	word, _ := record[subsystem].(string)
	return word, true, nil
}

// Driver is the driver of the realization of identity, asked under its lock: the recorded one, unless that one says
// the deployment is absent, which forgets it, and else the one the host selects (D-DRV-1).
func (s *stageHost) Driver(ctx context.Context, identity spec.Ref) (spec.SelectedDriver, error) {
	load, n, err := s.call.node(opRealize, identity)
	if err != nil {
		return nil, err
	}
	if n == nil {
		return nil, callerror.Errorf("not_found", "%s of %q: it is no node of the call (D-ROLE-7)", opRealize, identity)
	}
	records, subsystem := load.drivenBy(n)
	word, _, err := recordedDriver(subsystem, identity)
	if err != nil {
		return nil, err
	}
	if word != "" && s.stateOf(ctx, load, n) == "absent" {
		if err := s.Record(identity, stage.DriverRecord, spec.SelectedDriver{}); err != nil {
			return nil, err
		}
	}
	word, err = driverWord(ctx, subsystem, records)
	return spec.SelectedDriver{subsystem: word}, err
}

// stateOf is the state the driver of the deployment n of load answers for it, and nothing where it gives no answer.
func (s *stageHost) stateOf(ctx context.Context, load *loadedProject, n *linkedNode) string {
	driver, in, err := s.call.driven(ctx, load, n)
	if err != nil {
		return ""
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return ""
	}
	out, err := callProvider(ctx, driver, opStatus, load.refs[n], raw)
	if err != nil { // a driver that serves no status gives no answer
		return ""
	}
	var status spec.StatusOutput
	if err := json.Unmarshal(out, &status); err != nil {
		return ""
	}
	return status.State
}

// driverPlugin is the plugin of the driver of a deployment, and the driver's word (D-DRV-1).
func driverPlugin(ctx context.Context, subsystem string, records []spec.Ref) (servingPlugin, string, error) {
	word, err := driverWord(ctx, subsystem, records)
	if err != nil {
		return servingPlugin{}, "", err
	}
	p, err := pluginOfDriver(ctx, subsystem, word)
	return p, word, err
}

// deploymentDriver is the driver of a deployment, running (D-DRV-1).
func deploymentDriver(ctx context.Context, subsystem string, records []spec.Ref) (provider, error) {
	p, word, err := driverPlugin(ctx, subsystem, records)
	if err != nil {
		return provider{}, err
	}
	return providerIn(ctx, p, "driver", word)
}

// deploymentOf is the deployment whose driver drives n: the one it is written in, where that one's kind drives n's
// kind itself, and else n (D-DRV-1).
func (n *linkedNode) deploymentOf() *linkedNode {
	if n.Parent != nil && !n.IsBeside && slices.Contains(n.Parent.Project.kinds.Kinds[n.Parent.Kind].Drive, string(n.word())) {
		return n.Parent.deploymentOf()
	}
	return n
}

// drivenBy names the driver of the deployment n of load: its subsystem, and the deployments whose records say it,
// that of the one whose driver drives n first (D-DRV-1).
func (load *loadedProject) drivenBy(n *linkedNode) ([]spec.Ref, string) {
	of := n.deploymentOf()
	records := []spec.Ref{load.refs[of]}
	if of != n {
		records = append(records, load.refs[n])
	}
	return records, string(of.word())
}
