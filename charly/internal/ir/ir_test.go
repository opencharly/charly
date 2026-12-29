package ir

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/opencharly/spec/climodel"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

var update = flag.Bool("update", false, "write what the tests see into testdata")

func body(t *testing.T, text string) spec.Opaque {
	t.Helper()
	var out map[string]any
	if err := yaml.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var value spec.Opaque
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func stack(t *testing.T, bodies ...string) Stack {
	t.Helper()
	s := Stack{
		Override: []spec.Name{"mine", "debian", "linux"},
		Name: func(name string) (string, error) {
			value, ok := map[string]string{"HOME": "/home/ada", "USER": "ada", "ARCH": "amd64", "BUILD_ARCH": "x86_64", "GID": "7"}[name]
			if !ok {
				return "", errors.New("the image does not say it")
			}
			return value, nil
		},
		Resolve: func(address string) (string, error) {
			if strings.HasSuffix(address, "/gone") {
				return "", errors.New("404")
			}
			return strings.Repeat("d", 64), nil
		},
	}
	for i, text := range bodies {
		s.Candy = append(s.Candy, Candy{Identity: spec.Ref(fmt.Sprint("candy", i)), Body: body(t, text), Copy: func(name string) (spec.Digest, error) {
			if name == "gone" {
				return "", errors.New("gone: no such file")
			}
			return spec.Digest("sha256:" + strings.Repeat("c", 64)), nil
		}})
	}
	return s
}

// lines has one action a line, after the contract has read them as the IR of a build.
func lines(t *testing.T, ir []spec.Action) string {
	t.Helper()
	data, err := json.Marshal(ir)
	if err != nil {
		t.Fatal(err)
	}
	var in spec.BuildInput
	request := fmt.Sprintf(`{"identity":"box","start":{"form":"image","digest":"sha256:%064d"},"form":"image","os":{},"init":{},"label":{"box":"box","os":"deb"},"ir":%s}`, 1, data)
	if err := climodel.DecodeReceivedJSON("#BuildInput", []byte(request), &in); err != nil {
		t.Errorf("the contract refuses the IR: %v", err)
	}
	var out strings.Builder
	encode := json.NewEncoder(&out)
	encode.SetEscapeHTML(false)
	for _, action := range ir {
		if err := encode.Encode(action); err != nil {
			t.Fatal(err)
		}
	}
	return out.String()
}

const everything = `
description: d
var: {TOP: /srv/app}
package: [curl, {name: 'helm:chart', config: {a: 1}}]
package_repo: {tools: {url: 'https://example.org/tools'}}
user: {ada: {}, web: {uid: 7}}
file:
  '${TOP}/a': {content: 'as ${HOME} is', scope: user}
  /b: {copy: files/b, mode: '0755'}
  /c: {link: '${TOP}/a'}
  /d: {download: {url: 'https://example.org/${ARCH}/${BUILD_ARCH}'}}
  /e: {extract: {url: 'https://example.org/e', sha256: SUM}}
  /f: {dir: true, owner: web}
provide: {env: {APP: {value: '${TOP}/x'}}}
path_append: ['${TOP}/bin', /opt]
step:
  - {check: c, file: /b}
  - {run: r, command: 'echo ${TOP} ${USER} ${SHELL_ONE} $HOME', guard: {creates: '${TOP}/done'}, scope: user}
  - {run: r2, command: 'true', guard: {unless: 'test -d ${HOME}'}, run_as: web}
service:
  web: {exec: 'run ${TOP}', env: {A: '${TOP}'}, working_dir: '${TOP}'}
  db: {}
  cron:
os_override:
  linux: {package: [from-linux], file: {/b: {content: linux}, /linux: {content: linux}}, var: {TOP: /linux}}
  debian: {file: {/linux: {content: debian}}, var: {TOP: /debian}, service: {web: {exec: debian}}}
  mine: {package: [from-mine], var: {TOP: /mine}}
  other: {package: [never]}
`

func TestTheIROfAStack(t *testing.T) {
	s := stack(t, `{description: first, package: [first], os_override: {debian: {file: {/first: {content: x}}}}}`, strings.ReplaceAll(everything, "SUM", strings.Repeat("e", 64)))
	s.Package = []any{"of-the-system"}
	ir, err := Compile(s)
	if err != nil {
		t.Fatal(err)
	}
	got := lines(t, ir)
	const file = "testdata/ir.jsonl"
	if *update {
		if err := os.WriteFile(file, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// TestCompilingChangesNoBody: the load keeps the bodies for every other stack.
func TestCompilingChangesNoBody(t *testing.T) {
	s := stack(t, strings.ReplaceAll(everything, "SUM", strings.Repeat("e", 64)))
	before := fmt.Sprint(s.Candy[0].Body)
	for range 2 {
		if _, err := Compile(s); err != nil {
			t.Fatal(err)
		}
	}
	if after := fmt.Sprint(s.Candy[0].Body); after != before {
		t.Errorf("before\n%s\nafter\n%s", before, after)
	}
}

// TestTheStartArtifactIsNotInstalledAgain: what it has gives no action, and neither do the packages of its system.
func TestTheStartArtifactIsNotInstalledAgain(t *testing.T) {
	s := stack(t, `{package: [has]}`, `{package: [adds]}`)
	s.Package, s.Has = []any{"of-the-system"}, 1
	ir, err := Compile(s)
	if want := `{"package":{"name":"adds"}}` + "\n"; err != nil || lines(t, ir) != want {
		t.Errorf("got %s, %v", lines(t, ir), err)
	}
}

func TestASkillGoesToEachHarnessOfTheStack(t *testing.T) {
	harness := `{service: {pi: {exec: pi, skill_dir: '${HOME}/skills', agent_dir: /agents}, web: {exec: web}}}`
	skills := []Skill{
		{Owner: "candy0", File: map[string]spec.Digest{"a/SKILL.md": "sha256:" + spec.Digest(strings.Repeat("a", 64)), "a/references/x.md": "sha256:" + spec.Digest(strings.Repeat("b", 64))}},
		{Owner: "candy1", Agent: true, File: map[string]spec.Digest{"b.md": "sha256:" + spec.Digest(strings.Repeat("c", 64))}},
		{Owner: "not-here", File: map[string]spec.Digest{"n/SKILL.md": ""}},
	}
	for has, want := range []string{"/home/ada/skills/a/SKILL.md /home/ada/skills/a/references/x.md /agents/b.md", "/home/ada/skills/a/SKILL.md /home/ada/skills/a/references/x.md /agents/b.md", ""} {
		s := stack(t, `{}`, harness)
		s.Skill, s.Has = skills, has
		ir, err := Compile(s)
		if err != nil {
			t.Fatal(err)
		}
		lines(t, ir)
		var got []string
		for _, action := range ir {
			if file := object(action["file"]); file != nil {
				got = append(got, text(file["path"]))
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("with %d there: got %q, want %q", has, got, want)
		}
	}
}

// A skill goes below the directory the service has in the stack, once, however many candies say something of it.
func TestASkillGoesBelowTheDirectoryOfTheMergedService(t *testing.T) {
	bodies := []string{`{service: {pi: {exec: pi, skill_dir: /a}}}`, `{service: {pi: {skill_dir: /b}}}`, `{service: {pi: {env: {X: y}}}}`}
	// The skill of the last candy is not in a start artifact that has only the others.
	for has, want := range []string{"/b/s.md /b/t.md", "/b/s.md /b/t.md", "/b/t.md", ""} {
		s := stack(t, bodies...)
		s.Skill, s.Has = []Skill{
			{Owner: "candy0", File: map[string]spec.Digest{"s.md": "sha256:" + spec.Digest(strings.Repeat("a", 64))}},
			{Owner: "candy2", File: map[string]spec.Digest{"t.md": "sha256:" + spec.Digest(strings.Repeat("b", 64))}},
		}, has
		ir, err := Compile(s)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, action := range ir {
			if file := object(action["file"]); file != nil {
				got = append(got, text(file["path"]))
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("with %d there: got %q, want %q", has, got, want)
		}
	}
}

func TestWhatNoStackCanHave(t *testing.T) {
	for text, want := range map[string]string{
		`{file: {/a: {copy: gone}}}`:                                  "candy0: /a: gone: no such file",
		`{file: {'${NOPE}/a': {content: a}}}`:                         "path: ${NOPE} is no variable of the candy",
		`{file: {'${REL}/a': {content: a}}, var: {REL: rel}}`:         `path: "rel/a" is not absolute`,
		`{file: {/a: {link: '${NOPE}'}}}`:                             "link: ${NOPE} is no variable",
		`{file: {/a: {download: {url: 'https://e/${NOPE}'}}}}`:        "url: ${NOPE} is no variable",
		`{file: {/a: {extract: {url: '${NOPE}/gone'}}}}`:              "url: ${NOPE} is no variable",
		`{file: {/a: {extract: {url: 'https://e/gone'}}}}`:            "candy0: /a: 404",
		`{provide: {env: {A: {value: '${UID}'}}}}`:                    "A: ${UID}: the image does not say it",
		`{path_append: ['${NOPE}']}`:                                  "value: ${NOPE} is no variable",
		`{step: [{run: r, render: {}, guard: {creates: /a}}]}`:        `the step "r" renders a document`,
		`{step: [{run: r, command: '${UID}', guard: {creates: /a}}]}`: `the step "r": ${UID}: the image`,
		`{step: [{run: r, command: a, guard: {creates: '${NOPE}'}}]}`: `the step "r": invalid: creates: ${NOPE}`,
		`{step: [{run: r, command: a, guard: {unless: '${UID}'}}]}`:   `the step "r": ${UID}: the image`,
		`{service: {a: {exec: a, env: {A: '${NOPE}'}}}}`:              "a: invalid: A: ${NOPE} is no variable",
		`{service: {a: {exec: a, working_dir: '${NOPE}'}}}`:           "a: invalid: working_dir: ${NOPE}",
		`{service: {a: {exec: a, skill_dir: '${NOPE}'}}}`:             "a: invalid: skill_dir: ${NOPE}",
		`{service: {a: {exec: a, agent_dir: '${NOPE}'}}}`:             "a: invalid: agent_dir: ${NOPE}",
	} {
		if _, err := Compile(stack(t, text)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", text, err, want)
		}
	}
}

// TestOneServiceHasOneExec, that of a candy the start artifact has included (D-CANDY-3).
func TestOneServiceHasOneExec(t *testing.T) {
	s := stack(t, `{service: {web: {exec: a}, db: {exec: db}}}`, `{service: {web: {exec: b}, db: {}}}`)
	s.Has = 1
	_, err := Compile(s)
	if err == nil || err.Error() != "invalid: candy0 and candy1 both give the service web an `exec` (D-CANDY-3)" {
		t.Errorf("got %v", err)
	}
}

// TestTheLabelsOfAStack: they have what the whole stack says, each name charly supplies with its value (D-CANDY-8,
// D-CANDY-9, D-CAP-6).
func TestTheLabelsOfAStack(t *testing.T) {
	s := stack(t, `{package: [curl], provide: {env: {A: {value: '${HOME}/a'}, B: {value: b}}}, use: {gpu: {}, outbound: {}, env: {X: {}, Y: {}}},
  service: {web: {exec: 'run ${HOME}', env: {A: '${HOME}'}, working_dir: '${HOME}/w'}}, alias: {a: {command: one}},
  step: [{run: r, command: a, guard: {creates: /a}}, {check: c, phase: artifact, file: {path: '${TOP}/a', content: ['${HOME}', '${SHELL_ONE}']}}], var: {TOP: /top}}`,
		`{need: {gpu: {}, env: {X: {}}}, provide: {env: {B: {value: later}}}, service: {web: {env: {B: b}}, db: {}}, alias: {b: {command: two}},
  mount: {z: {path: '~/z', lease: shared, writable: true, pull: [{url: x}]}, a: {path: /a, lease: exclusive}},
  step: [{harness_check: h, phase: deployment}], os_override: {debian: {service: {db: {exec: debian}}}}}`)
	s.Has = 1
	before := fmt.Sprint(s.Candy)
	label, err := Label(s)
	if err != nil {
		t.Fatal(err)
	}
	if after := fmt.Sprint(s.Candy); after != before {
		t.Errorf("the bodies were\n%s\nand are\n%s", before, after)
	}
	data, err := json.Marshal(label)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	delete(got, "box")
	delete(got, "os")
	for field, want := range map[string]string{
		"service": `{"db":{"exec":"debian"},"web":{"exec":"run ${HOME}","env":{"A":"/home/ada","B":"b"},"working_dir":"/home/ada/w"}}`,
		"need":    `{"env":{"X":{}},"gpu":{}}`,
		"use":     `{"env":{"Y":{}},"outbound":{}}`,
		"provide": `{"env":{"A":{"value":"/home/ada/a"},"B":{"value":"later"}}}`,
		"alias":   `{"a":{"command":"one"},"b":{"command":"two"}}`,
		"step":    `[{"check":"c","phase":"artifact","file":{"content":["/home/ada","${SHELL_ONE}"],"path":"/top/a"}},{"harness_check":"h","phase":"deployment"}]`,
		"mount":   `[{"name":"a","path":"/a","lease":"exclusive"},{"name":"z","path":"~/z","lease":"shared","writable":true}]`,
	} {
		if string(got[field]) != want {
			t.Errorf("%s is\n%s\nwant\n%s", field, got[field], want)
		}
		delete(got, field)
	}
	if len(got) != 0 {
		t.Errorf("and it has %v", got)
	}
	for text, want := range map[string]string{
		`{provide: {env: {A: {value: '${UID}'}}}}`:         "candy0: A: ${UID}: the image does not say it",
		`{service: {a: {working_dir: '${NOPE}'}}}`:         "candy0: a: invalid: working_dir: ${NOPE}",
		`{step: [{check: c, file: {path: ['${UID}/a']}}]}`: "candy0: step: ${UID}: the image",
	} {
		if _, err := Label(stack(t, text)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %s", text, err, want)
		}
	}
}

// TestOfTwoValuesForOneNameTheLaterStands, whatever each is: only two with names of their own are one value.
func TestOfTwoValuesForOneNameTheLaterStands(t *testing.T) {
	named := func() any { return map[string]any{"a": 1} }
	for _, c := range []struct{ have, more, want any }{
		{named(), "b", "b"}, {"b", named(), named()}, {named(), map[string]any{"b": 2}, map[string]any{"a": 1, "b": 2}},
	} {
		if got := union(c.have, c.more); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v and %v are %v, want %v", c.have, c.more, got, c.want)
		}
	}
}

// TestOfTwoEntriesWithOneNameTheMostSpecificStands: a package that the candy and its overrides name is one package, as
// the nearest of them writes it (D-SRC-2).
func TestOfTwoEntriesWithOneNameTheMostSpecificStands(t *testing.T) {
	s := stack(t, `{description: d, package: [redis, {name: "helm:web", config: {a: 1}}, jq], path_append: [/opt, /bin], os_override: {
  linux: {package: [{name: "helm:web", config: {a: 2}}, curl], path_append: [/opt]},
  debian: {package: [{name: redis, config: {b: 1}}, {name: "helm:web", config: {a: 3}}]}}}`)
	s.Package = nil
	got, err := Compile(s)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"package":{"name":"jq"}},{"package":{"name":"curl"}},{"package":{"config":{"b":1},"name":"redis"}},` +
		`{"package":{"config":{"a":3},"name":"helm:web"}},{"env":{"append":true,"name":"PATH","value":"/bin"},"scope":"user"},{"env":{"append":true,"name":"PATH","value":"/opt"},"scope":"user"}]`
	if data, err := json.Marshal(got); err != nil || string(data) != want {
		t.Errorf("got  %s, %v\nwant %s", data, err, want)
	}
}

// TestAStepOfAnOverrideAdds: a step has no name, so it replaces no other one (D-SRC-2). What an override adds counts
// for the check of the artifact and for the accounts, as what the candy itself writes.
func TestAStepOfAnOverrideAdds(t *testing.T) {
	s := stack(t, `{step: [{run: one, command: one, guard: {creates: /a}}], os_override: {debian: {
  step: [{run: two, command: two, guard: {creates: /b}}, {check: there, phase: artifact, file: {path: /a}}], user: {ada: {}}}}}`)
	got, err := Compile(s)
	if out := lines(t, got); err != nil || !strings.Contains(out, `"command":"one"`) || !strings.Contains(out, `"command":"two"`) {
		t.Errorf("got %s, %v", out, err)
	}
	if got := s.ArtifactCheck(); got != "there" {
		t.Errorf("the check of the artifact is %q", got)
	}
	if got := object(s.Merged()[0].Body["user"])["ada"]; got == nil || s.Candy[0].Body["user"] != nil {
		t.Errorf("the accounts are %v, and the written body has %v", got, s.Candy[0].Body["user"])
	}
}

// TestARepositoryOfPackagesHasTheNamesInItsAddresses (D-SCH-14), and no address is a file of the host that builds.
func TestARepositoryOfPackagesHasTheNamesInItsAddresses(t *testing.T) {
	got, err := Compile(stack(t, `{package_repo: {r: {url: 'https://e/${ARCH}', gpgkey: 'https://e/${BUILD_ARCH}.gpg'}}}`))
	if out := lines(t, got); err != nil || !strings.Contains(out, `"url":"https://e/amd64"`) || !strings.Contains(out, `"gpgkey":"https://e/x86_64.gpg"`) {
		t.Errorf("got %s, %v", out, err)
	}
	for text, want := range map[string]string{
		`{package_repo: {r: {url: 'https://e/${NOPE}'}}}`:                    "url: ${NOPE} is no variable",
		`{package_repo: {r: {url: 'https://e', gpgkey: 'https://${NOPE}'}}}`: "gpgkey: ${NOPE} is no variable",
		`{file: {/a: {download: {url: 'file:///etc/shadow'}}}}`:              "is a file of the host that builds",
		`{file: {/a: {extract: {url: 'FILE:///a', sha256: aa}}}}`:            "is a file of the host that builds",
	} {
		if _, err := Compile(stack(t, text)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", text, err, want)
		}
	}
}

// written gives each candy of a stack its bodies as the loader does: as written, and with a default of the schema.
func written(t *testing.T, s Stack, defaults string) Stack {
	t.Helper()
	for i := range s.Candy {
		s.Candy[i].Written = s.Candy[i].Body
		s.Candy[i].Body = body(t, defaults)
	}
	return s
}

// TestADefaultOfALaterCandyReplacesNothing: of what two candies say of one service, need or mount point, a default is
// not one of the values (D-CANDY-8, D-CAP-6). A service is one action, of all that is said of it, and a mount point one
// entry.
func TestADefaultOfALaterCandyReplacesNothing(t *testing.T) {
	s := stack(t, `{}`, `{}`)
	for i, one := range []struct{ written, full string }{
		{`{service: {s: {exec: x, restart: never}}, need: {kvm: {exclusive: true}}, mount: {m: {path: /a, lease: shared}}}`,
			`{service: {s: {exec: x, restart: never}}, need: {kvm: {exclusive: true}}, mount: {m: {path: /a, lease: shared}}}`},
		{`{service: {s: {env: {K: v}}}, need: {kvm: {}}, mount: {m: {path: /b}}}`,
			`{service: {s: {env: {K: v}, restart: always}}, need: {kvm: {exclusive: false}}, mount: {m: {path: /b, lease: exclusive}}}`},
	} {
		s.Candy[i].Written, s.Candy[i].Body = body(t, one.written), body(t, one.full)
	}
	got, err := Compile(s)
	if out, want := lines(t, got), `{"service":{"env":{"K":"v"},"exec":"x","name":"s","restart":"never"}}`+"\n"; err != nil || out != want {
		t.Errorf("got %s, %v, want %s", out, err, want)
	}
	s.Has = 2
	if got, err := Compile(s); err != nil || len(got) != 0 {
		t.Errorf("what the start artifact has is not installed again: %v, %v", got, err)
	}
	label, err := Label(s)
	data, merr := json.Marshal(label)
	if err != nil || merr != nil {
		t.Fatal(err, merr)
	}
	for _, want := range []string{`"restart":"never"`, `"exclusive":true`, `"mount":[{"name":"m","path":"/b","lease":"shared"}]`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("the labels have no %s: %s", want, data)
		}
	}
	// the defaults stand where no author wrote a value
	one := written(t, stack(t, `{service: {s: {exec: x}}}`), `{service: {s: {exec: x, restart: always}}}`)
	if got, err := Compile(one); err != nil || !strings.Contains(lines(t, got), `"restart":"always"`) {
		t.Errorf("got %v, %v", got, err)
	}
}

// TestEveryFieldThatMayNameWhatCharlySuppliesDoes (D-SCH-14), except in a check that runs elsewhere.
func TestEveryFieldThatMayNameWhatCharlySuppliesDoes(t *testing.T) {
	s := stack(t, `{user: {bob: {shell: '${HOME}/sh'}}, provide: {endpoint: {web: {port: 1, path: '${HOME}/i'}}}, use: {env: {K: {default: '${USER}'}}},
  step: [{check: here, command: 'ls ${HOME}'}, {check: there, on: {host: {}}, command: 'ls ${HOME} ${TOP}'}], var: {TOP: /top}}`)
	got, err := Compile(s)
	if out := lines(t, got); err != nil || !strings.Contains(out, `"shell":"/home/ada/sh"`) {
		t.Errorf("got %s, %v", out, err)
	}
	label, err := Label(s)
	data, merr := json.Marshal(label)
	if err != nil || merr != nil {
		t.Fatal(err, merr)
	}
	for _, want := range []string{`"path":"/home/ada/i"`, `"default":"ada"`, `ls /home/ada"`, `ls ${HOME} /top"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("the labels have no %s: %s", want, data)
		}
	}
	for text, want := range map[string]string{
		`{user: {bob: {shell: '${NOPE}'}}}`:                                      "shell: ${NOPE} is no variable",
		`{step: [{run: r, command: a, background: true, guard: {creates: /a}}]}`: "has a `background` or a `timeout`",
		`{step: [{run: r, command: a, timeout: 10m, guard: {creates: /a}}]}`:     "has a `background` or a `timeout`",
	} {
		if _, err := Compile(stack(t, text)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", text, err, want)
		}
	}
	if _, err := Compile(stack(t, `{step: [{run: r, command: a, timeout: 60s, background: false, guard: {creates: /a}}]}`)); err != nil {
		t.Errorf("the defaults are no modifier: %v", err)
	}
}

// TestACandyThatSaysNothingKeepsWhatIsSaid: of services, needs and mount points.
func TestACandyThatSaysNothingKeepsWhatIsSaid(t *testing.T) {
	s := stack(t, `{service: {s: {exec: x}}, need: {kvm: {}}}`, `{}`, `{user: {bob: }}`)
	for i := range s.Candy {
		s.Candy[i].Written = s.Candy[i].Body
	}
	got, err := Compile(s)
	if out := lines(t, got); err != nil || !strings.Contains(out, `{"service":{"exec":"x","name":"s"}}`) || !strings.Contains(out, `{"user":{"name":"bob"}}`) {
		t.Errorf("got %s, %v", out, err)
	}
	label, err := Label(s)
	data, merr := json.Marshal(label)
	if err != nil || merr != nil || !strings.Contains(string(data), `"exec":"x"`) || !strings.Contains(string(data), `"kvm"`) || strings.Contains(string(data), `"mount"`) {
		t.Errorf("got %s, %v, %v", data, err, merr)
	}
}

// TestWhatAnOverrideWritesStands over what the candy writes beside it (D-SRC-2).
func TestWhatAnOverrideWritesStands(t *testing.T) {
	s := stack(t, `{service: {s: {exec: x, restart: never}}, os_override: {debian: {service: {s: {exec: y, restart: always}}}}}`)
	s.Candy[0].Written = s.Candy[0].Body
	s.Override = []spec.Name{"debian"}
	got, err := Compile(s)
	if out := lines(t, got); err != nil || !strings.Contains(out, `"exec":"y","name":"s","restart":"always"`) {
		t.Errorf("got %s, %v", out, err)
	}
}

// TestAnAddressThatIsNoneIsNotOfTheHost and is left to the download.
func TestAnAddressThatIsNoneIsNotOfTheHost(t *testing.T) {
	s := stack(t, `{file: {/a: {download: {url: 'https://%zz/a'}}}}`)
	s.Resolve = func(address string) (string, error) { return "", errors.New("no address: " + address) }
	if _, err := Compile(s); err == nil || !strings.Contains(err.Error(), "no address") {
		t.Errorf("got %v", err)
	}
}

// TestACandyWithoutServicesBetweenTwoKeepsBoth: what was written and what the schema filled in before it stay.
func TestACandyWithoutServicesBetweenTwoKeepsBoth(t *testing.T) {
	s := stack(t, `{}`, `{}`, `{}`)
	for i, one := range []struct{ written, full string }{
		{`{service: {s: {exec: x, restart: never}}}`, `{service: {s: {exec: x, restart: never, working_dir: /d}}}`},
		{`{package: [a]}`, `{package: [a]}`},
		{`{service: {s: {env: {K: v}}}}`, `{service: {s: {env: {K: v}, restart: always}}}`},
	} {
		s.Candy[i].Written, s.Candy[i].Body = body(t, one.written), body(t, one.full)
	}
	want := []string{`"restart":"never"`, `"working_dir":"/d"`, `"exec":"x"`}
	got, err := Compile(s)
	out := lines(t, got)
	label, lerr := Label(s)
	data, merr := json.Marshal(label)
	for _, of := range []string{out, string(data)} {
		for _, one := range want {
			if !strings.Contains(of, one) {
				t.Errorf("no %s in %s", one, of)
			}
		}
	}
	if err != nil || lerr != nil || merr != nil {
		t.Error(err, lerr, merr)
	}
}

// what both write of it is one (D-CAP-6, D-DEF-7). A need has no `default` (D-CAP-1).
func TestACapabilityIsAsTheMostSpecificCandyWritesIt(t *testing.T) {
	for _, c := range []struct {
		earlier, later, need, use string
	}{
		{`{need: {env: {X: {}}, gpu: {}}}`, `{use: {env: {X: {default: d}}, gpu: {}}}`, `{}`, `{"env":{"X":{"default":"d"}},"gpu":{}}`},
		{`{use: {env: {X: {default: d}, Y: {}}}}`, `{need: {env: {X: {}}}}`, `{"env":{"X":{}}}`, `{"env":{"Y":{}}}`},
		{`{need: {memory: {ram: {size: 1G}}}}`, `{use: {memory: {ram: {exclusive: true}}}}`, `{}`, `{"memory":{"ram":{"exclusive":true,"size":"1G"}}}`},
		{`{use: {env: {X: {}}}}`, `{need: {env: {X: {}}}, use: {env: {X: {}}}}`, `{"env":{"X":{}}}`, `{}`},
	} {
		s := stack(t, c.earlier, c.later)
		label, err := Label(s)
		if err != nil {
			t.Fatal(err)
		}
		for field, is := range map[string]struct {
			got  any
			want string
		}{"need": {label.Need, c.need}, "use": {label.Use, c.use}} {
			data, err := json.Marshal(is.got)
			if err != nil {
				t.Fatal(err)
			}
			if got := string(data); got != is.want && (is.want != `{}` || got != `null`) {
				t.Errorf("%s then %s: %s is %s, want %s", c.earlier, c.later, field, got, is.want)
			}
		}
	}
}

// TestAnEntryACandyDidNotWriteStaysAsItsBodyHasIt: the other form has the kind, and not this name of it.
func TestAnEntryACandyDidNotWriteStaysAsItsBodyHasIt(t *testing.T) {
	s := stack(t, `{use: {env: {X: {}}}}`, `{need: {env: {Y: {}}}}`)
	s.Candy[1].Written = map[string]any{} // the entry is one of a default
	label, err := Label(s)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(label.Need)
	if got := string(data); err != nil || got != `{"env":{"Y":{}}}` {
		t.Errorf("need is %s, %v", got, err)
	}
}
