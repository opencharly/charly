package stage

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// networkHost is the fake host with the states of the other deployments, by identity.
type networkHost struct {
	*fakeHost
	states  map[spec.Ref]map[spec.Name]any
	awaited []spec.Ref
}

func (h *networkHost) Await(id spec.Ref) (func() error, error) {
	h.awaited = append(h.awaited, id)
	return h.fakeHost.Await(id)
}

func (h *networkHost) Recorded(id spec.Ref, name spec.Name, into any) (bool, error) {
	state, other := h.states[id]
	if !other {
		return h.fakeHost.Recorded(id, name, into)
	}
	value, ok := state[name]
	if !ok {
		return false, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return true, err
	}
	return true, json.Unmarshal(raw, into)
}

// TestTheProviderOfANetworkIsRealizedBeforeItsUsers (D-CAP-9): a user is refused while the provider is not there, and
// waits for the provider's lock while it is realized.
func TestTheProviderOfANetworkIsRealizedBeforeItsUsers(t *testing.T) {
	for _, c := range []struct {
		state map[spec.Name]any
		ok    bool
	}{
		{map[spec.Name]any{}, false},
		{map[spec.Name]any{Moved: spec.StatusOutput{State: "absent"}}, false},
		{map[spec.Name]any{Moved: spec.StatusOutput{State: "stopped"}}, true},
	} {
		h := &networkHost{fakeHost: newHost(), states: map[spec.Ref]map[spec.Name]any{"net": c.state}}
		d := deployment()
		d.After = []spec.Ref{"net", "net"}
		_, _, err := (&Command{Host: h, Deployment: d}).Realize(context.Background(), nil)
		switch {
		case c.ok:
			if err != nil || !slices.Equal(h.awaited, []spec.Ref{"net"}) || h.locked != h.unlocked {
				t.Errorf("%v: %v, waited for %v, %d locks and %d releases", c.state, err, h.awaited, h.locked, h.unlocked)
			}
		case err == nil || !strings.Contains(err.Error(), "net provides its network and is not realized") || len(h.methods()) > 0:
			t.Errorf("%v: %v, called %v", c.state, err, h.methods())
		}
	}
}

// TestTheProviderOfANetworkIsRemovedAfterItsUsers (D-CAP-9): not while another deployment has a binding to it.
func TestTheProviderOfANetworkIsRemovedAfterItsUsers(t *testing.T) {
	own := deployment().Identity
	uses := map[spec.Name]any{bindings: map[spec.Name]held{"network.shop": {Key: "type:network", From: own}}}
	for _, c := range []struct {
		to    string
		state map[spec.Name]any
		ok    bool
	}{
		{"absent", uses, false},
		{"stopped", uses, true},
		{"absent", map[spec.Name]any{bindings: map[spec.Name]held{}}, true},
		{"absent", map[spec.Name]any{bindings: map[spec.Name]held{"env.DB": {Key: "type:env", From: own}}}, true},
	} {
		h := &networkHost{fakeHost: newHost(), states: map[spec.Ref]map[spec.Name]any{"app": c.state}}
		d := deployment()
		d.Others = []spec.Ref{"app"}
		err := (&Command{Host: h, Deployment: d}).Transition(context.Background(), c.to)
		switch {
		case c.ok && err != nil:
			t.Errorf("%s %v: %v", c.to, c.state, err)
		case !c.ok && (err == nil || !strings.Contains(err.Error(), "app uses its network") || len(h.methods()) > 0):
			t.Errorf("%s %v: %v, called %v", c.to, c.state, err, h.methods())
		}
	}
}
