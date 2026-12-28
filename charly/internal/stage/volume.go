package stage

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// VolumeKey is the registry key of the volume kind: its methods go to the driver the host selects for volumes.
const VolumeKey spec.Key = "kind:volume"

// Mounted is the volume behind one mount of a deployment (D-VOL-2): a node of its own, or the implicit inner
// volume of the mount.
type Mounted struct {
	Mount    spec.Name   `json:"mount"`
	Identity spec.Ref    `json:"identity"`
	Body     spec.Opaque `json:"body"`
	Inner    bool        `json:"inner,omitempty"` // it goes with the deployment (D-VOL-5)
	// what the volume's `from:` and other references resolve to (D-DEF-3, D-VOL-7), and the driver the host
	// selects for volumes (D-DRV-1)
	// Place is where the volume is when the deployment it is written in mounts it already: core realizes, starts
	// and removes nothing of it (D-VOL-8).
	Place     *spec.VolumePlace        `json:"place,omitempty"`
	Reference map[string]spec.Resolved `json:"reference,omitempty"`
	Driver    spec.SelectedDriver      `json:"driver,omitempty"`
}

// reference is the volume's references; the method table takes an empty map, never none.
func (m Mounted) reference() map[string]spec.Resolved {
	if m.Reference == nil {
		return map[string]spec.Resolved{}
	}
	return m.Reference
}

// volumes is the name under which the deployment's state keeps the volumes it mounts.
const volumes spec.Name = "volumes"

type mountedVolumes struct {
	Item []Mounted `json:"item"`
}

// realizeVolumes makes the volume of each mount and sets it running, and answers the places by mount name
// (D-VOL-8). The record of them is kept first, so that a realization that fails halfway can still be removed.
func (c *Command) realizeVolumes(ctx context.Context) (map[string]spec.VolumePlace, error) {
	d := c.Deployment
	if len(d.Mounted) == 0 {
		return nil, nil
	}
	own := slices.DeleteFunc(slices.Clone(d.Mounted), func(m Mounted) bool { return m.Place != nil })
	if err := c.Host.Record(d.Identity, volumes, mountedVolumes{Item: own}); err != nil {
		return nil, err
	}
	places := make(map[string]spec.VolumePlace, len(d.Mounted))
	for _, m := range d.Mounted {
		if m.Place != nil {
			places[string(m.Mount)] = *m.Place
			continue
		}
		raw, err := c.Host.Arms(ctx, VolumeKey, "realize", m.Identity, spec.RealizeInput{
			Identity: m.Identity, Body: m.Body, Binding: []spec.Binding{}, Reference: m.reference(), Driver: m.Driver,
			Parent: d.Parent, // it is realized where the deployment runs (D-VOL-8)
		}, nil)
		if err != nil {
			return nil, fmt.Errorf("volume %s: %w", m.Identity, err)
		}
		var out spec.RealizeOutput
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, fmt.Errorf("volume %s: %w", m.Identity, err)
		}
		if out.Volume == nil {
			return nil, callerror.Errorf("internal", "volume %s: the driver answered no place", m.Identity)
		}
		places[string(m.Mount)] = *out.Volume
		if err := c.move(ctx, m, "running"); err != nil {
			return nil, err
		}
	}
	return places, nil
}

func (c *Command) move(ctx context.Context, m Mounted, to string) error {
	in := spec.TransitionInput{Identity: m.Identity, Body: m.Body, Reference: m.reference(), To: to}
	if _, err := c.Host.Call(ctx, VolumeKey, "transition", m.Identity, in); err != nil {
		return fmt.Errorf("volume %s: %w", m.Identity, err)
	}
	return nil
}

// recordedVolumes are the volumes the deployment's last realization mounted.
func (c *Command) recordedVolumes() ([]Mounted, error) {
	var had mountedVolumes
	_, err := c.Host.Recorded(c.Deployment.Identity, volumes, &had)
	return had.Item, err
}
