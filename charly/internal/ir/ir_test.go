package ir

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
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
	request := fmt.Sprintf(`{"identity":"box","start":{"form":"image","digest":"sha256:%064d"},"form":"image","ir":%s}`, 1, data)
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

func TestWhatNoStackCanHave(t *testing.T) {
	for text, want := range map[string]string{
		`{file: {/a: {copy: gone}}}`:                                  "candy0: /a: gone: no such file",
		`{file: {'${NOPE}/a': {content: a}}}`:                         "path: ${NOPE} is no variable of the candy",
		`{file: {'${REL}/a': {content: a}}, var: {REL: rel}}`:         `path: "rel/a" is not absolute`,
		`{file: {/a: {link: '${NOPE}'}}}`:                             "link: ${NOPE} is no variable",
		`{file: {/a: {download: {url: 'https://e/${NOPE}'}}}}`:        "url: ${NOPE} is no variable",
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
