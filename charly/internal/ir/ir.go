// Package ir compiles a stack into its IR: the actions that install it, in their order (D-IR-1).
package ir

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/spec"
)

// Candy is a box or a candy of a stack.
type Candy struct {
	Identity spec.Ref
	Body     spec.Opaque                       // its defaults applied
	Copy     func(string) (spec.Digest, error) // puts a file of its repository into the store (D-IR-9)
	// Written is the body as its author wrote it, without the defaults of the schema that Body has.
	Written spec.Opaque
}

// Skill is a skill or an agent definition whose owner is a candy of the stack: its files by their place below the
// directory of its harness.
type Skill struct {
	Owner spec.Ref
	Agent bool
	File  map[string]spec.Digest
}

// Stack is what is compiled.
type Stack struct {
	Candy []Candy // in the order they are installed
	// Has is how many of them the start artifact has already: they give no action.
	Has   int
	Skill []Skill
	// Override are the keys of `os_override:` that match, the most specific first (D-SRC-2).
	Override []spec.Name
	Package  []any // those every build of the system gets
	// Name is the value of a name charly supplies (D-SCH-14).
	Name func(string) (string, error)
	// Resolve is the sha256 of a download that carries none (D-STORE-5).
	Resolve func(address string) (string, error)
}

// Compile is the IR of a stack. A candy's repositories come before its packages, its packages before its users and
// files, and all of these before its steps and services, which use them.
func Compile(s Stack) ([]spec.Action, error) {
	c := compiler{stack: s, out: []spec.Action{}, exec: map[string]spec.Ref{}, last: map[string]spec.Ref{}}
	if s.Has == 0 {
		c.packages(s.Package)
	}
	bodies := make([]candy, len(s.Candy))
	var errs []error
	var start map[string]map[string]string // the directories of the services in the start artifact
	for i, one := range s.Merged() {
		if i == s.Has {
			start = c.directories()
		}
		bodies[i] = candy{Candy: one, body: one.Body}
		errs = append(errs, c.serviceOnce(bodies[i]), c.services(bodies[i]))
	}
	if s.Has == len(bodies) {
		start = c.directories()
	}
	for i, one := range bodies {
		if i >= s.Has {
			errs = append(errs, c.candy(one))
		}
	}
	c.skills(start)
	return c.out, errors.Join(errs...)
}

// ArtifactCheck is the first check of the phase `artifact` of the part of the stack the start artifact does not have, or
// "" when there is none. The checks of the other part ran when that artifact was built.
func (s Stack) ArtifactCheck() string {
	for _, one := range s.Merged()[min(s.Has, len(s.Candy)):] {
		for _, step := range list(one.Body["step"]) {
			if of := object(step); text(of["phase"]) == "artifact" { // of a check alone: a harness looks at a deployment
				return text(of["check"])
			}
		}
	}
	return ""
}

type compiler struct {
	stack Stack
	out   []spec.Action
	exec  map[string]spec.Ref // who gives a service its `exec`
	// what the stack says of its services, with the defaults and as written, and who says the last of each
	done, wrote any
	last        map[string]spec.Ref
}

// candy is a Candy with the content its operating system gives it.
type candy struct {
	Candy
	body spec.Opaque
}

// Merged are the candies, each with what `os_override:` has for the system added.
func (s Stack) Merged() []Candy {
	out := slices.Clone(s.Candy)
	for i := range out {
		out[i].Body = override(out[i].Body, s.Override)
		if out[i].Written != nil {
			out[i].Written = override(out[i].Written, s.Override)
		}
	}
	return out
}

// override adds what `os_override:` has for the system. A list adds, and of two entries with one name the most specific
// stands (D-SRC-2).
func override(body spec.Opaque, keys []spec.Name) spec.Opaque {
	of := object(body["os_override"])
	out := maps.Clone(body)
	for _, key := range slices.Backward(keys) {
		for field, value := range object(of[string(key)]) {
			switch value := value.(type) {
			case []any:
				less := slices.DeleteFunc(slices.Clone(list(out[field])), func(one any) bool {
					name := entryName(one) // a step has none, so it replaces no other
					return name != "" && slices.ContainsFunc(value, func(other any) bool { return entryName(other) == name })
				})
				out[field] = append(less, value...)
			case map[string]any:
				all := maps.Clone(object(out[field]))
				if all == nil {
					all = map[string]any{}
				}
				maps.Copy(all, value)
				out[field] = all
			}
		}
	}
	return out
}

// entryName is the name of an entry of a list: the entry itself, or the `name` it has.
func entryName(entry any) string {
	if of := object(entry); of != nil {
		return text(of["name"])
	}
	return text(entry)
}

func object(value any) map[string]any {
	switch v := value.(type) {
	case spec.Opaque:
		return v
	case map[string]any:
		return v
	}
	return nil
}

func list(value any) []any { v, _ := value.([]any); return v }

func text(value any) string { v, _ := value.(string); return v }

// serviceOnce says that no two candies give one service an `exec` (D-CANDY-3).
func (c *compiler) serviceOnce(one candy) error {
	var errs []error
	services := object(one.body["service"])
	for _, name := range slices.Sorted(maps.Keys(services)) {
		if object(services[name])["exec"] == nil {
			continue
		}
		if other, ok := c.exec[name]; ok {
			errs = append(errs, callerror.Errorf("invalid", "%s and %s both give the service %s an `exec` (D-CANDY-3)", other, one.Identity, name))
		}
		c.exec[name] = one.Identity
	}
	return errors.Join(errs...)
}

func (c *compiler) add(word string, value map[string]any, scope any) {
	action := spec.Action{word: value}
	if scope != nil {
		action["scope"] = scope
	}
	c.out = append(c.out, action)
}

func (c *compiler) packages(names []any) {
	for _, one := range names {
		if of := object(one); of != nil {
			c.add("package", of, nil)
			continue
		}
		c.add("package", map[string]any{"name": one}, nil)
	}
}

// named adds an action for each entry of a map by its name, which then is a field of the action.
func (c *compiler) named(word, key string, entries any, change func(value map[string]any) error) error {
	var errs []error
	all := object(entries)
	for _, name := range slices.Sorted(maps.Keys(all)) {
		value := maps.Clone(object(all[name]))
		if value == nil {
			value = map[string]any{}
		}
		value[key] = name
		if err := change(value); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			continue
		}
		scope := value["scope"] // a file says it
		if word == "env" {
			scope = "user"
		}
		c.add(word, value, scope)
	}
	return errors.Join(errs...)
}

func (c *compiler) candy(one candy) error {
	errs := []error{c.named("package_repo", "name", one.body["package_repo"], func(repo map[string]any) error {
		return errors.Join(c.replace(one, repo, "url"), c.replace(one, repo, "gpgkey"))
	})}
	c.packages(list(one.body["package"]))
	errs = append(errs,
		c.named("user", "name", one.body["user"], func(user map[string]any) error { return c.place(one, user, "shell") }),
		c.named("file", "path", one.body["file"], func(file map[string]any) error { return c.file(one, file) }),
		c.named("env", "name", object(one.body["provide"])["env"], func(env map[string]any) error {
			return c.replace(one, env, "value")
		}))
	for _, dir := range list(one.body["path_append"]) {
		env := map[string]any{"name": "PATH", "value": dir, "append": true}
		errs = append(errs, c.place(one, env, "value"))
		c.add("env", env, "user")
	}
	for _, step := range list(one.body["step"]) {
		errs = append(errs, c.step(one, object(step)))
	}
	c.addServices(one)
	for i, err := range errs {
		if err != nil {
			errs[i] = fmt.Errorf("%s: %w", one.Identity, err)
		}
	}
	return errors.Join(errs...)
}

// services takes in what a candy says of its services, with its names substituted. A service is one action, of all
// that the stack says of it, and it is in the image only where a candy the start artifact does not have says something.
func (c *compiler) services(one candy) error {
	done, wrote := object(clone(one.body["service"])), object(clone(one.Written["service"]))
	if len(done) == 0 {
		return nil
	}
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(done)) {
		errs = append(errs, within(one, name, c.service(one, object(done[name]))))
		_ = c.service(one, object(wrote[name])) // the same texts, so the same errors
		c.last[name] = one.Identity             // one the start artifact has is never added
	}
	c.done = union(c.done, done)
	c.wrote = union(c.wrote, wrote) // a candy that has services wrote them
	return errors.Join(errs...)
}

// addServices adds the actions of the services that no later candy says more of.
func (c *compiler) addServices(one candy) {
	for _, name := range slices.Sorted(maps.Keys(object(one.body["service"]))) {
		if c.last[name] != one.Identity {
			continue
		}
		value := maps.Clone(object(overlaid(c.done, c.wrote)[name]))
		if value == nil {
			value = map[string]any{} // one that says nothing: it is switched on
		}
		value["name"] = name
		c.add("service", value, value["scope"])
	}
}

// overlaid is what the bodies with their defaults say, and over it what the authors wrote: a default of a later candy
// does not replace what an earlier one wrote.
func overlaid(done, wrote any) map[string]any {
	if object(wrote) == nil {
		return object(done)
	}
	return object(union(done, wrote))
}

func (c *compiler) service(one candy, service map[string]any) error {
	env := maps.Clone(object(service["env"]))
	if env != nil {
		service["env"] = env
	}
	dirs := []string{"working_dir", "skill_dir", "agent_dir"}
	errs := make([]error, 0, len(dirs)+len(env))
	for _, dir := range dirs {
		errs = append(errs, c.place(one, service, dir))
	}
	for name := range env {
		errs = append(errs, c.replace(one, env, name))
	}
	return errors.Join(errs...)
}

func (c *compiler) file(one candy, file map[string]any) error {
	errs := []error{c.place(one, file, "path"), c.place(one, file, "link")}
	if from := text(file["copy"]); from != "" {
		digest, err := one.Copy(from)
		file["copy"] = string(digest)
		errs = append(errs, err)
	}
	for _, effect := range []string{"download", "extract"} {
		of := maps.Clone(object(file[effect]))
		if of == nil {
			continue
		}
		file[effect] = of
		err := c.replace(one, of, "url")
		if at, bad := url.Parse(text(of["url"])); err == nil && bad == nil && at.Scheme == "file" {
			err = callerror.Errorf("invalid", "%s is a file of the host that builds; a candy copies a file of its repository with `copy` (D-IR-9)", of["url"])
		}
		if err == nil && of["sha256"] == nil {
			var sum string
			if sum, err = c.stack.Resolve(text(of["url"])); err == nil {
				of["sha256"] = sum
			}
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (c *compiler) step(one candy, step map[string]any) error {
	intent := text(step["run"])
	switch {
	case intent == "": // a check, or work of a harness: neither installs anything
		return nil
	case step["command"] == nil:
		return callerror.Errorf("unavailable", "the step %q renders a document, and no action of the IR does", intent)
	}
	// The action of a command has no field for either, and a step is not run without what it says.
	if step["background"] == true || step["timeout"] != nil && step["timeout"] != "60s" {
		return callerror.Errorf("unavailable", "the step %q has a `background` or a `timeout`, and no action of the IR does", intent)
	}
	guard := maps.Clone(object(step["guard"]))
	run := map[string]any{"command": step["command"], "guard": guard}
	if step["run_as"] != nil {
		run["run_as"] = step["run_as"]
	}
	err := errors.Join(c.known(one, run, "command"), c.place(one, guard, "creates"), c.known(one, guard, "unless"))
	if err != nil {
		return fmt.Errorf("the step %q: %w", intent, err)
	}
	c.add("command", run, step["scope"])
	return nil
}

// directories are where the services the stack has so far keep their skills and agents, by service and field.
func (c *compiler) directories() map[string]map[string]string {
	out := map[string]map[string]string{}
	for name, service := range object(overlaid(c.done, c.wrote)) {
		out[name] = map[string]string{"skill_dir": text(object(service)["skill_dir"]), "agent_dir": text(object(service)["agent_dir"])}
	}
	return out
}

// skills adds the files of each skill whose owner the stack composes, below the directory of each service that has one
// (D-KIND-10). The start artifact has those of an owner it composes where the directory is as it was there.
func (c *compiler) skills(start map[string]map[string]string) {
	at := map[spec.Ref]int{}
	for i, one := range c.stack.Candy {
		at[one.Identity] = i
	}
	services := c.directories()
	for _, name := range slices.Sorted(maps.Keys(services)) {
		for _, skill := range c.stack.Skill {
			field := "skill_dir"
			if skill.Agent {
				field = "agent_dir"
			}
			owner, ok := at[skill.Owner]
			dir := services[name][field]
			if !ok || dir == "" || owner < c.stack.Has && dir == start[name][field] {
				continue
			}
			for _, file := range slices.Sorted(maps.Keys(skill.File)) {
				c.add("file", map[string]any{"path": path.Join(dir, file), "copy": string(skill.File[file])}, nil)
			}
		}
	}
}

var variable = regexp.MustCompile(`\$\{([A-Z_][A-Z0-9_]*)\}`)

var supplied = []string{"HOME", "USER", "UID", "GID", "ARCH", "BUILD_ARCH"}

// substitute replaces each `${NAME}` by its value (D-SCH-14). One that is no variable of the candy and no name charly
// supplies stays: in a script it is a variable of the shell.
func (c *compiler) substitute(one candy, text string) (string, error) {
	var errs []error
	out := variable.ReplaceAllStringFunc(text, func(at string) string {
		name := at[2 : len(at)-1]
		if value, ok := object(one.body["var"])[name].(string); ok {
			return value
		}
		if !slices.Contains(supplied, name) {
			return at
		}
		value, err := c.stack.Name(name)
		if err != nil {
			errs = append(errs, fmt.Errorf("${%s}: %w", name, err))
		}
		return value
	})
	return out, errors.Join(errs...)
}

// known substitutes in a field that is a script.
func (c *compiler) known(one candy, in map[string]any, field string) (err error) {
	if in[field] != nil {
		in[field], err = c.substitute(one, text(in[field]))
	}
	return err
}

// replace substitutes in a field that names no other variable.
func (c *compiler) replace(one candy, in map[string]any, field string) error {
	before := variable.FindAllStringSubmatch(text(in[field]), -1)
	for _, name := range before {
		if _, ok := object(one.body["var"])[name[1]]; !ok && !slices.Contains(supplied, name[1]) {
			return callerror.Errorf("invalid", "%s: %s is no variable of the candy and no name charly supplies (D-VAL-26)", field, name[0])
		}
	}
	return c.known(one, in, field)
}

// place substitutes in an absolute path.
func (c *compiler) place(one candy, in map[string]any, field string) error {
	if in[field] == nil {
		return nil
	}
	if err := c.replace(one, in, field); err != nil {
		return err
	}
	if at := text(in[field]); !strings.HasPrefix(at, "/") {
		return callerror.Errorf("invalid", "%s: %q is not absolute (D-VAL-26)", field, at)
	}
	return nil
}
