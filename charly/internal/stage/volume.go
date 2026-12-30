package stage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// VolumeKey is the registry key of the volume kind: the methods of a volume go to the driver that realized it, or
// to the one the host selects for volumes (D-DRV-1).
const VolumeKey spec.Key = "kind:volume"

// Mounted is the volume behind one mount of a deployment (D-VOL-2): a node of its own, or the implicit inner
// volume of the mount.
type Mounted struct {
	Mount    spec.Name   `json:"mount"`
	Identity spec.Ref    `json:"identity"`
	Body     spec.Opaque `json:"body"`
	Inner    bool        `json:"inner,omitempty"` // it goes with the deployment (D-VOL-5)
	// what the volume's `from:` and other references resolve to (D-DEF-3, D-VOL-7)
	// Place is where the volume is when the deployment it is written in mounts it already: core realizes, starts
	// and removes nothing of it (D-VOL-8).
	Place     *spec.VolumePlace        `json:"place,omitempty"`
	Reference map[string]spec.Resolved `json:"reference,omitempty"`
	// At is where its driver realizes it: the deployment around the one that mounts it, or its own identity on the host.
	At       spec.GrantKey        `json:"-"`
	Artifact spec.WireArtifactRef `json:"-"` // the image its `from:` starts it as; only `realize` takes it (D-VOL-7)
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
	Item   []Mounted `json:"item"`             // what a start runs (D-VOL-8)
	Former []Mounted `json:"former,omitempty"` // no longer mounted; its inner volumes go with the deployment (D-VOL-5)
}

// held are all the volumes of the record.
func (m mountedVolumes) held() []Mounted { return append(slices.Clone(m.Item), m.Former...) }

// mounting is the record once own is what is mounted: what was mounted before stays in it, for the removal.
func (m mountedVolumes) mounting(own []Mounted) mountedVolumes {
	former := slices.DeleteFunc(m.held(), func(was Mounted) bool {
		return slices.ContainsFunc(own, func(is Mounted) bool { return is.Identity == was.Identity })
	})
	return mountedVolumes{Item: own, Former: former}
}

// realizeVolumes makes the volume of each mount and sets it running, and answers the places by mount name
// (D-VOL-8). The record of them is kept first, so that a realization that fails halfway can still be removed.
func (c *Command) realizeVolumes(ctx context.Context) (map[string]spec.VolumePlace, error) {
	d := c.Deployment
	if len(d.Mounted) == 0 {
		return nil, nil
	}
	own := slices.DeleteFunc(slices.Clone(d.Mounted), func(m Mounted) bool { return m.Place != nil })
	had, err := c.recordedVolumes()
	if err != nil {
		return nil, err
	}
	if err := c.Host.Record(d.Identity, volumes, had.mounting(own)); err != nil {
		return nil, err
	}
	places := make(map[string]spec.VolumePlace, len(d.Mounted))
	for _, m := range d.Mounted {
		if m.Place != nil {
			places[string(m.Mount)] = *m.Place
			continue
		}
		place, err := c.realizeVolume(ctx, m, d.Parent)
		if err != nil {
			return nil, err
		}
		places[string(m.Mount)] = place
	}
	return places, nil
}

// realizeVolume makes one volume and sets it running under that volume's own lock: of two deployments that mount
// one volume, the second waits until the first has made and filled it (D-VOL-4, D-LAW-5).
func (c *Command) realizeVolume(ctx context.Context, m Mounted, parent spec.VenueOutput) (place spec.VolumePlace, err error) {
	end, err := c.Host.Await(m.Identity)
	if err != nil {
		return place, fmt.Errorf("volume %s: %w", m.Identity, err)
	}
	defer func() { err = errors.Join(err, end()) }()
	driver, err := c.Host.Driver(ctx, m.Identity)
	if err != nil {
		return place, fmt.Errorf("volume %s: %w", m.Identity, err)
	}

	raw, err := c.Host.Arms(ctx, VolumeKey, "realize", m.Identity, spec.RealizeInput{
		Artifact: m.Artifact,
		Identity: m.Identity, Body: m.Body, Binding: []spec.Binding{}, Reference: m.reference(), Driver: driver,
		Parent: parent, // it is realized where the deployment runs (D-VOL-8)
	}, nil)
	if err != nil {
		return place, fmt.Errorf("volume %s: %w", m.Identity, err)
	}
	if err := c.Host.Record(m.Identity, Placed, map[string]spec.GrantKey{"at": m.At}); err != nil {
		return place, err
	}
	if err := c.Host.Record(m.Identity, DriverRecord, driver); err != nil { // with it the place counts, see Stays
		return place, err
	}
	var out spec.RealizeOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		return place, fmt.Errorf("volume %s: %w", m.Identity, err)
	}
	if out.Volume == nil {
		return place, callerror.Errorf("internal", "volume %s: the driver answered no place", m.Identity)
	}
	return *out.Volume, c.move(ctx, m, "running")
}

func (c *Command) move(ctx context.Context, m Mounted, to string) error {
	in := spec.TransitionInput{Identity: m.Identity, Body: m.Body, Reference: m.reference(), To: to}
	if _, err := c.Host.Call(ctx, VolumeKey, "transition", m.Identity, in); err != nil {
		return fmt.Errorf("volume %s: %w", m.Identity, err)
	}
	if to == "absent" {
		return c.forgetDriver(m.Identity)
	}
	return nil
}

// Stays reports whether the deployment is at the place that its state records: a driver has realized it, or a volume of
// its own, and that is not absent yet (D-DRV-1, D-VOL-8). recorded reads one record of a deployment or a volume.
func Stays(identity spec.Ref, recorded func(identity spec.Ref, name spec.Name, into any) (bool, error)) (bool, error) {
	var had mountedVolumes
	if _, err := recorded(identity, volumes, &had); err != nil {
		return false, err
	}
	realized := []spec.Ref{identity}
	for _, m := range had.held() {
		if m.Inner {
			realized = append(realized, m.Identity)
		}
	}
	for _, r := range realized {
		var driver spec.SelectedDriver
		if _, err := recorded(r, DriverRecord, &driver); err != nil || len(driver) > 0 {
			return err == nil, err
		}
	}
	return false, nil
}

// unmountVolumes records, once realize has succeeded, that a deployment without any mount runs no volume any more.
// What it mounted before stays recorded, for its removal.
func (c *Command) unmountVolumes() error {
	if len(c.Deployment.Mounted) > 0 {
		return nil // realizeVolumes recorded them
	}
	had, err := c.recordedVolumes()
	if err != nil || len(had.Item) == 0 {
		return err
	}
	return c.Host.Record(c.Deployment.Identity, volumes, had.mounting([]Mounted{}))
}

// recordedVolumes are the deployment's volumes as its state records them.
func (c *Command) recordedVolumes() (mountedVolumes, error) {
	var had mountedVolumes
	_, err := c.Host.Recorded(c.Deployment.Identity, volumes, &had)
	return had, err
}
