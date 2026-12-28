package ir

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/opencharly/spec/spec"
)

// Label are the labels that say what a whole stack has, the part of its start artifact included (D-CANDY-8). A name
// charly supplies has its value in them, because who reads a label has no project.
func Label(s Stack) (spec.Labels, error) {
	c := compiler{stack: s}
	all := map[string]any{}
	var step, mount []any
	var errs []error
	for _, of := range s.Candy {
		one := candy{Candy: of, body: override(of.Body, s.Override)}
		body := clone(one.body).(map[string]any)
		services, env := object(body["service"]), object(object(body["provide"])["env"])
		for _, name := range slices.Sorted(maps.Keys(services)) {
			errs = append(errs, within(one, name, c.service(one, object(services[name]))))
		}
		for _, name := range slices.Sorted(maps.Keys(env)) {
			errs = append(errs, within(one, name, c.replace(one, object(env[name]), "value")))
		}
		for _, field := range []string{"service", "need", "use", "provide", "alias"} {
			if body[field] != nil {
				all[field] = union(all[field], body[field])
			}
		}
		for _, check := range list(body["step"]) {
			if of := object(check); of["check"] == nil && of["harness_check"] == nil {
				continue
			}
			known, err := c.everywhere(one, check)
			errs = append(errs, within(one, "step", err))
			step = append(step, known)
		}
		points := object(body["mount"])
		for _, name := range slices.Sorted(maps.Keys(points)) {
			point := map[string]any{"name": name}
			for _, field := range []string{"path", "lease", "writable"} {
				if value := object(points[name])[field]; value != nil {
					point[field] = value
				}
			}
			mount = append(mount, point)
		}
	}
	// What one candy of the stack needs, no other uses (D-CAP-6).
	use := object(all["use"])
	for kind, needed := range object(all["need"]) {
		used := object(use[kind])
		for name := range object(needed) {
			delete(used, name)
		}
		if used != nil && len(used) == 0 {
			delete(use, kind)
		}
	}
	for field, value := range map[string][]any{"step": step, "mount": mount} {
		if value != nil {
			all[field] = value
		}
	}
	var out spec.Labels
	data, err := json.Marshal(all)
	return out, errors.Join(errors.Join(errs...), err, json.Unmarshal(data, &out))
}

func within(one candy, name string, err error) error {
	if err != nil {
		return fmt.Errorf("%s: %s: %w", one.Identity, name, err)
	}
	return nil
}

// clone is a value of a body without its Go types, which nothing shares.
func clone(value any) any {
	if of := object(value); of != nil {
		out := make(map[string]any, len(of))
		for name, one := range of {
			out[name] = clone(one)
		}
		return out
	}
	if all, ok := value.([]any); ok {
		out := make([]any, len(all))
		for i, one := range all {
			out[i] = clone(one)
		}
		return out
	}
	return value
}

// union has the entries of both by their names. Of two values for one name, the one later in the stack stands.
func union(have, more any) any {
	into, from := object(have), object(more)
	if into == nil || from == nil {
		return more
	}
	for name, value := range from {
		into[name] = union(into[name], value)
	}
	return into
}

// everywhere substitutes in each text of a value.
func (c *compiler) everywhere(one candy, value any) (any, error) {
	var errs []error
	switch v := value.(type) {
	case string:
		return c.substitute(one, v)
	case map[string]any:
		for name := range v {
			var err error
			v[name], err = c.everywhere(one, v[name])
			errs = append(errs, err)
		}
	case []any:
		for i := range v {
			var err error
			v[i], err = c.everywhere(one, v[i])
			errs = append(errs, err)
		}
	}
	return value, errors.Join(errs...)
}
