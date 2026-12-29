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
	done, wrote := map[string]any{}, map[string]any{} // what the bodies say, with the defaults and as written
	var step []any
	var errs []error
	for _, of := range s.Merged() {
		one := candy{Candy: of, body: of.Body}
		body, written := object(clone(one.body)), object(clone(one.Written))
		errs = append(errs, c.names(one, body))
		_ = c.names(one, written) // the same texts, so the same errors
		// A capability is needed or used as the most specific candy that writes it says (D-CAP-6); of one candy that
		// says both, needed.
		for _, field := range []string{"service", "use", "need", "provide", "alias", "mount"} {
			if other := map[string]string{"need": "use", "use": "need"}[field]; other != "" {
				move(done, other, field, body[field])
				move(wrote, other, field, body[field])
			}
			if body[field] != nil {
				done[field] = union(done[field], body[field])
			}
			if written[field] != nil {
				wrote[field] = union(wrote[field], written[field])
			}
		}
		for _, check := range list(body["step"]) {
			if of := object(check); of["check"] == nil && of["harness_check"] == nil {
				continue
			}
			known, err := c.ofTheVenue(one, check)
			errs = append(errs, within(one, "step", err))
			step = append(step, known)
		}
	}
	all := map[string]any{}
	for field := range done {
		all[field] = overlaid(done[field], wrote[field])
	}
	points := object(all["mount"])
	mount := make([]any, 0, len(points))
	for _, name := range slices.Sorted(maps.Keys(points)) {
		point := map[string]any{"name": name}
		for _, field := range []string{"path", "lease", "writable"} {
			point[field] = object(points[name])[field]
		}
		mount = append(mount, point)
	}
	for _, kind := range object(all["need"]) {
		for _, entry := range object(kind) {
			delete(object(entry), "default") // only a `use:` entry carries one (D-CAP-1)
		}
	}
	all["step"], all["mount"] = step, mount
	var out spec.Labels
	data, err := json.Marshal(all)
	return out, errors.Join(errors.Join(errs...), err, json.Unmarshal(data, &out))
}

// move takes from one form to the other the entries of the capabilities that written names, so that what two candies
// write of one is merged (D-DEF-7). A kind left without an entry goes.
func move(all map[string]any, from, to string, written any) {
	for kind, entries := range object(written) {
		had := object(object(all[from])[kind])
		if had == nil {
			continue
		}
		for name := range object(entries) {
			if value, ok := had[name]; ok {
				all[to] = union(all[to], map[string]any{kind: map[string]any{name: value}})
				delete(had, name)
			}
		}
		if len(had) == 0 {
			delete(object(all[from]), kind)
		}
	}
}

// names substitutes in the fields of a body that a label has and that may name what charly supplies (D-SCH-14).
func (c *compiler) names(one candy, body map[string]any) error {
	var errs []error
	each := func(of any, change func(entry map[string]any) error) {
		all := object(of)
		for _, name := range slices.Sorted(maps.Keys(all)) {
			errs = append(errs, within(one, name, change(object(all[name]))))
		}
	}
	each(body["service"], func(service map[string]any) error { return c.service(one, service) })
	provide := object(body["provide"])
	each(provide["env"], func(env map[string]any) error { return c.replace(one, env, "value") })
	each(provide["endpoint"], func(endpoint map[string]any) error { return c.place(one, endpoint, "path") })
	each(object(body["use"])["env"], func(env map[string]any) error { return c.replace(one, env, "default") })
	return errors.Join(errs...)
}

// ofTheVenue substitutes in a check. One that runs elsewhere keeps the names charly supplies, whose values are those of
// where it runs.
func (c *compiler) ofTheVenue(one candy, check any) (any, error) {
	if object(check)["on"] == nil {
		return c.everywhere(one, check)
	}
	there := compiler{stack: c.stack}
	there.stack.Name = func(name string) (string, error) { return "${" + name + "}", nil }
	return there.everywhere(one, check)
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
