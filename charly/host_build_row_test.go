package main

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	"cuelabs.dev/go/oci/ociregistry"
	"cuelabs.dev/go/oci/ociregistry/ocimem"
	"github.com/opencontainers/go-digest"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"
	"google.golang.org/grpc"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"github.com/opencharly/spec/storeroot"
)

// baker serves `build` of the kind candy. What it makes is its start artifact as it is.
type baker struct {
	pb.CharlyClient
	t      *testing.T
	key    string
	built  []spec.BuildInput
	answer spec.Digest // in place of the key of what it made
	keeps  bool        // puts nothing into the store
	fails  int         // ends so many calls with an error, after its `put`
	mu     sync.Mutex  // deployments of one box, realized at once, each ask for its build
}

func (b *baker) Build(ctx context.Context, in *pb.BuildInput, _ ...grpc.CallOption) (*pb.BuildOutput, error) {
	var asked spec.BuildInput
	if err := json.Unmarshal(in.GetBuild(), &asked); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.built = append(b.built, asked)
	var made spec.Digest
	if !b.keeps {
		core := overSocket(b.t, coreHostServerFor(b.key))
		got, err := core.Get(ctx, &pb.GetInput{Get: fmt.Appendf(nil, `{"artifact":%q}`, asked.Start.Digest), HeaderJson: in.GetHeaderJson()})
		if err != nil {
			return nil, err
		}
		var start spec.StoreValueWire
		if err := json.Unmarshal(got.GetGet(), &start); err != nil {
			return nil, err
		}
		dir := filepath.Join(b.t.TempDir(), "made")
		if err := os.CopyFS(dir, os.DirFS(string(start.Artifact))); err != nil {
			return nil, err
		}
		put, err := core.Put(ctx, &pb.PutInput{Put: fmt.Appendf(nil, `{"artifact":%q}`, dir), HeaderJson: in.GetHeaderJson()})
		if err != nil {
			return nil, err
		}
		var kept spec.PutOutput
		if err := json.Unmarshal(put.GetPut(), &kept); err != nil {
			return nil, err
		}
		made = kept.Digest
	}
	if b.keeps {
		key, err := artifactKey(asked)
		if err != nil {
			return nil, err
		}
		made = key
	}
	if b.answer != "" {
		made = b.answer
	}
	if b.fails > 0 {
		b.fails--
		return nil, errors.New("the build ends here")
	}
	out, err := json.Marshal(spec.BuildOutput{Artifact: spec.WireArtifactRef{Form: asked.Form, Digest: made}})
	return &pb.BuildOutput{Build: out}, err
}

// imagesIn is a registry with one image, and an image store of the test's own.
func imagesIn(t *testing.T) {
	t.Helper()
	debianIn(t)
	cache := t.TempDir()
	t.Setenv("CHARLY_CACHE_HOME", cache)
	t.Cleanup(func() { // the views in it are read-only
		if err := storekit.RemoveView(cache); err != nil {
			t.Error(err)
		}
	})
}

// debianIn is a registry with one image, whose only account beside root is ada.
func debianIn(t *testing.T) {
	t.Helper()
	const repo = "library/debian"
	registry := ocimem.New()
	blob := func(mediaType string, data []byte) v1.Descriptor {
		of := v1.Descriptor{MediaType: mediaType, Digest: digest.FromBytes(data), Size: int64(len(data))}
		if _, err := registry.PushBlob(t.Context(), repo, of, bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
		return of
	}
	const passwd = "ada:x:1000:100::/home/of-ada:/bin/sh\n"
	var layer bytes.Buffer
	files := tar.NewWriter(&layer)
	err := files.WriteHeader(&tar.Header{Name: "etc/passwd", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(passwd))})
	_, written := files.Write([]byte(passwd))
	if err := errors.Join(err, written, files.Close()); err != nil {
		t.Fatal(err)
	}
	manifest := v1.Manifest{MediaType: v1.MediaTypeImageManifest, Config: blob(v1.MediaTypeImageConfig, []byte(`{"os":"linux","architecture":"`+runtime.GOARCH+`"}`)), Layers: []v1.Descriptor{blob(v1.MediaTypeImageLayer, layer.Bytes())}}
	manifest.SchemaVersion = 2
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := registry.PushManifest(t.Context(), repo, "slim", data, v1.MediaTypeImageManifest); err != nil {
		t.Fatal(err)
	}
	before := registryAt
	t.Cleanup(func() { registryAt = before })
	registryAt = func(host, _ string) (ociregistry.Interface, error) {
		if host != "docker.io" {
			return nil, fmt.Errorf("nobody answers at %s", host)
		}
		return registry, nil
	}
}

const boxes = `repo: acme/app
src: {source: {description: d, oci: 'docker.io/library/debian:slim', os: deb}}
deb: {os: {description: d, family: debian, inherit: [linux], package_manager: apt, base_user: ada, inherit_package: [ca-certificates], init: {container: sup, system: sup}}}
sup: {init: {description: d, format: supervisord, unit_dir: /etc/supervisor/conf.d}}
tool:
  description: d
  package: [curl]
  os_override: {debian: {package: [of-debian]}, linux: {package: [of-linux]}, deb: {package: [of-deb]}, fedora: {package: [never]}}
lone: {description: in no stack, package: [curl]}
use-lone: {skill: {description: d, family: tools, owner: lone, location: skills/use-lone/SKILL.md, trigger: [t]}}
use-tool: {skill: {description: d, family: tools, owner: tool, location: skills/use-tool/SKILL.md, trigger: [t]}}
base: {description: d, from: src, require: [tool], file: {'${HOME}/a': {copy: files/a}}}
web:
  description: d
  from: base
  entrypoint: [/run, '${HOME}']
  file: {/b: {content: '${HOME}'}}
  service: {pi: {exec: pi, skill_dir: '${HOME}/skills'}}
other: {description: d, from: src, platform: [OTHER]}
here: {description: d, from: src, platform: [amd64, arm64]}
nowhere: {description: d, from: gone}
gone: {source: {description: d, oci: 'example.org/a:b', os: deb}}
unmade: {description: d, from: src, file: {/a: {copy: files/none}, /b: {copy: files/nor}}}
checked: {description: d, from: src, step: [{check: it is there, file: {path: /a}}]}
oncheck: {description: d, from: checked}
living: {description: d, from: src, step: [{check: it lives, phase: deployment, file: {path: /a}}]}
coming: {description: d, from: src, step: [{check: it comes up, phase: ready, file: {path: /a}}]}
judged: {description: d, from: src, step: [{harness_check: it looks right}]}
elsewhere: {description: d, from: src, step: [{check: the other one answers, file: {path: /a}, on: {node: here}}]}
disk: {source: {description: d, disk: {url: 'https://example.org/a.img'}, os: deb}}
ofdisk: {description: d, from: disk}
`

var boxFiles = map[string]string{
	"skills/use-lone/SKILL.md": "---\nname: use-lone\ndescription: d\n---\n# t\n",
	"files/a":                  "a file", "skills/use-tool/SKILL.md": "---\nname: use-tool\ndescription: d\n---\n# t\n", "skills/use-tool/references/more.md": "more",
	"skills/agents/use-tool.md": "---\nname: use-tool\ndescription: d\n---\n# t\n", "skills/agents/references/no.md": "no part of an agent definition",
}

// bakery is a loaded project of boxes, whose kind candy the baker serves, and what sends a request `build` to core as
// a command does.
func bakery(t *testing.T, document string) (*baker, *loadedProject, func(request string) (spec.BuildOutput, error)) {
	t.Helper()
	imagesIn(t)
	for _, root := range []string{"CHARLY_CONFIG_HOME", "CHARLY_STATE_HOME"} {
		t.Setenv(root, t.TempDir())
	}
	files := map[string]string{"charly.yml": strings.ReplaceAll(document, "OTHER", map[string]string{"amd64": "arm64", "arm64": "amd64"}[runtime.GOARCH])}
	for name, text := range boxFiles {
		files[name] = text
	}
	load, err := projectIn(t.Context(), writeTree(t, files), false).loaded(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	theProject.outcome.Store(&loadOutcome{project: load})
	t.Cleanup(func() { theProject.outcome.Store(nil) })
	kind := load.named["web"].Plugin
	b := &baker{t: t, key: kind.Key}
	knowCaller(t, kind)
	running(t, kind.Key, b, "kind:candy", opBuild)
	ctx, header := asking(t, servingPlugin{Key: "box@v1", Provide: []spec.Key{"subcommand:box"}}, "subcommand:box", "")
	return b, load, func(request string) (spec.BuildOutput, error) {
		var out spec.BuildOutput
		reply, err := relayHostRow(ctx, opBuild, "kind:candy", []byte(request), header)
		if err != nil {
			return out, callerror.Received(callerror.Answer(err), nil) // what the caller reads of it
		}
		return out, json.Unmarshal(reply, &out)
	}
}

func actions(t *testing.T, ir []spec.Action) string {
	t.Helper()
	data, err := json.Marshal(ir)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestABoxIsBuiltOnTheBoxItIsFrom: each box gets the actions of its own part of the stack, on the artifact of the one
// below, and is built once (D-IR-1, D-FORM-2, D-SRC-2, D-IR-9).
func TestABoxIsBuiltOnTheBoxItIsFrom(t *testing.T) {
	b, load, build := bakery(t, boxes)
	made, err := build(`{"identity":"web","form":"image"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.built) != 2 || b.built[0].Identity != "base" || b.built[1].Identity != "web" {
		t.Fatalf("it built %+v", b.built)
	}
	base, web := b.built[0], b.built[1]
	content := func(text string) string { return string(digest.FromString(text)) }
	if got, want := actions(t, base.Ir), `[{"package":{"name":"ca-certificates"}},{"package":{"name":"curl"}},{"package":{"name":"of-linux"}},{"package":{"name":"of-debian"}},{"package":{"name":"of-deb"}},`+
		`{"file":{"copy":"`+content("a file")+`","path":"/home/of-ada/a"}}]`; got != want {
		t.Errorf("base has\n%s\nwant\n%s", got, want)
	}
	if got, want := actions(t, web.Ir), `[{"file":{"content":"${HOME}","path":"/b"}},{"scope":"system","service":{"exec":"pi","name":"pi","restart":"always","scope":"system","skill_dir":"/home/of-ada/skills"}},`+
		`{"file":{"copy":"`+content(boxFiles["skills/use-tool/SKILL.md"])+`","path":"/home/of-ada/skills/use-tool/SKILL.md"}},`+
		`{"file":{"copy":"`+content("more")+`","path":"/home/of-ada/skills/use-tool/references/more.md"}}]`; got != want {
		t.Errorf("web has\n%s\nwant\n%s", got, want)
	}
	if len(base.Entrypoint) != 0 || fmt.Sprint(web.Entrypoint) != "[/run ${HOME}]" || web.Os["package_manager"] != "apt" || web.Init["unit_dir"] != "/etc/supervisor/conf.d" {
		t.Errorf("base starts %q, web %q in %v with %v", base.Entrypoint, web.Entrypoint, web.Os, web.Init)
	}
	for _, in := range []spec.BuildInput{base, web} {
		got, err := json.Marshal(in.Label)
		if err != nil {
			t.Fatal(err)
		}
		service := ""
		if in.Identity == "web" {
			service = `"service":{"pi":{"exec":"pi","restart":"always","scope":"system","skill_dir":"/home/of-ada/skills"}},`
		}
		const skill = `"skill":[{"name":"use-tool","description":"d","location":"skills/use-tool/SKILL.md","family":"tools","category":"development","trigger":["t"],"owner":"tool"}]`
		var one, other any
		if err := errors.Join(json.Unmarshal(got, &one), json.Unmarshal([]byte(`{"box":"`+string(in.Identity)+`","os":"deb",`+service+skill+`}`), &other)); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(one, other) {
			t.Errorf("%s has the labels\n%s\nwant\n%v", in.Identity, got, other)
		}
	}
	store, err := storekit.Open()
	if err != nil {
		t.Fatal(err)
	}
	below, err := load.imageOf(t.Context(), store, load.named["base"])
	if err != nil || web.Start != below || made.Artifact == below {
		t.Errorf("web starts from %v and is %v, base is %v: %v", web.Start, made.Artifact, below, err)
	}
	if again, err := build(`{"identity":"web","form":"image"}`); err != nil || again != made || len(b.built) != 2 {
		t.Errorf("a second build gives %v after %d builds, %v", again, len(b.built), err)
	}
}

// TestEachBoxHasAnImageOfItsOwn: whatever tells two boxes apart, their images differ (D-FORM-2, D-LAW-7).
func TestEachBoxHasAnImageOfItsOwn(t *testing.T) {
	const document = `repo: acme/app
src: {source: {description: d, oci: 'docker.io/library/debian:slim', os: deb}}
deb: {os: {description: d, family: debian, package_manager: apt, init: {container: sup, system: sup}}}
sup: {init: {description: d, format: supervisord, unit_dir: UNITS}}
serve: {description: d, from: src, entrypoint: [/serve]}
job: {description: d, from: src, entrypoint: [/run-once]}
web: {description: d, from: src, entrypoint: [/serve]}
`
	by := map[spec.Digest]string{}
	for _, units := range []string{"/etc/one", "/etc/two"} {
		_, _, build := bakery(t, strings.ReplaceAll(document, "UNITS", units))
		for _, box := range []string{"serve", "job", "web"} {
			made, err := build(`{"identity":"` + box + `","form":"image"}`)
			if err != nil {
				t.Fatal(err)
			}
			if other, ok := by[made.Artifact.Digest]; ok {
				t.Errorf("%s with %s has the image of %s", box, units, other)
			}
			by[made.Artifact.Digest] = box + " with " + units
		}
	}
}

func TestABoxThatCannotBeBuilt(t *testing.T) {
	b, _, build := bakery(t, boxes)
	for request, want := range map[string]string{
		`{"identity":"tool","form":"image"}`:            "unmet: build: tool has no `from:`",
		`{"identity":"web","form":"disk"}`:              "core builds no disk yet",
		`{"identity":"web"}`:                            "form",
		`{"identity":"src","form":"image"}`:             "is of the kind source, not candy",
		`{"identity":"other","form":"image"}`:           "other is not for " + runtime.GOARCH,
		`{"identity":"nowhere","form":"image"}`:         "gone: unavailable: example.org/a:b: nobody answers at example.org", // D-REF-11
		`{"identity":"unmade","form":"image"}`:          "unmade: invalid: unmade: /a: ",
		`{"identity":"unmade","form":"image" }`:         "\n/b: ",
		`{"identity":"ofdisk","form":"image"}`:          "no other origin than `oci`",
		`{"identity":"web","form":"image","start":"x"}`: "invalid",
	} {
		if out, err := build(request); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, %v, want %s", request, out, err, want)
		}
	}
	for _, box := range []string{"checked", "oncheck"} {
		want := `checked: unavailable: the check "it is there" runs on the box` // D-PROTO-29, and D-VERB-7: it writes no phase
		if _, err := build(`{"identity":"` + box + `","form":"image"}`); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: %v, want %s", box, err, want)
		}
	}
	if len(b.built) != 0 {
		t.Errorf("it built %+v", b.built)
	}
	if _, err := build(`{"identity":"here","form":"image"}`); err != nil {
		t.Errorf("a box for the platform of this host: %v", err)
	}
	// `charly check box` runs every check of the box's stack but one whose `on:` names another node (D-CHK-5).
	for box, check := range map[string]string{"living": "it lives", "coming": "it comes up", "judged": "it looks right"} {
		_, err := build(`{"identity":"` + box + `","form":"image"}`)
		if want := box + `: unavailable: the check "` + check + `"`; err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: %v", box, err)
		}
	}
	if _, err := build(`{"identity":"elsewhere","form":"image"}`); err != nil {
		t.Errorf("a box whose check is of another node: %v", err)
	}
}

// TestAnErrorOfCoreIsWhole: it is one #Error, about the node, whatever it was.
func TestAnErrorOfCoreIsWhole(t *testing.T) {
	n := &linkedNode{}
	p := &loadedProject{refs: map[*linkedNode]spec.Ref{n: "web"}}
	for _, c := range []struct {
		err        error
		code, text string
	}{
		{errors.New("no more room"), "internal", "no more room"},
		{fmt.Errorf("a: %w", callerror.Errorf("invalid", "b")), "invalid", "a: b"},
	} {
		var said *callerror.Error
		if !errors.As(p.whole(n, c.err), &said) || said.Said.Code != c.code || string(said.Said.Message) != c.text || said.Said.Identity != "web" {
			t.Errorf("%v is %+v", c.err, said)
		}
	}
}

// TestABoxFromADeploymentNeedsItsCapture, and core keeps none yet; so does a box from that box.
func TestABoxFromADeploymentNeedsItsCapture(t *testing.T) {
	load, _ := loadOf(t, "app: {pod: {description: d, from: lib.base}}\nweb: {description: d, from: app}\nover: {description: d, from: web}\n", "base: {source: {url: 'https://example.com/x'}}\n")
	store := storekit.OpenStoreDir(t.TempDir())
	for _, box := range []spec.Ref{"web", "over"} {
		_, err := load.imageOf(t.Context(), store, load.named[box])
		if want := "unavailable: app is a pod, and core keeps no capture of one yet"; err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("%s: %v, want %s", box, err, want)
		}
	}
}

// TestABoxIsBuiltAfterTheProjectIsValid: a plugin that resolves or validates a node cannot have a box built for it.
func TestABoxIsBuiltAfterTheProjectIsValid(t *testing.T) {
	_, load, _ := bakery(t, boxes)
	project := inTheProject(t)
	for what, ctx := range map[string]context.Context{
		"resolves":  context.WithValue(project, resolvingKey{}, true),
		"validates": context.WithValue(project, validatingKey{}, []*loadedProject{load}),
	} {
		id := t.Name() + what
		recordCoreCall(id, hostCoreCall{Key: "subcommand:box", Context: ctx})
		t.Cleanup(func() { forgetCoreCall(id) })
		header := fmt.Appendf(nil, `{"call_id":%q}`, id)
		_, err := relayHostRow(withHostCaller(t.Context(), "box@v1"), opBuild, "kind:candy", []byte(`{"identity":"web","form":"image"}`), header)
		if err == nil || !strings.Contains(err.Error(), "not validated yet") {
			t.Errorf("a plugin that %s: %v", what, err)
		}
	}
}

// TestAKindThatMakesAnotherArtifact is not believed.
func TestAKindThatMakesAnotherArtifact(t *testing.T) {
	b, _, build := bakery(t, boxes)
	b.answer = "sha256:" + spec.Digest(strings.Repeat("0", 64))
	if _, err := build(`{"identity":"base","form":"image"}`); err == nil || !strings.Contains(err.Error(), "not the one core asked it to make") {
		t.Errorf("got %v", err)
	}
	b, _, build = bakery(t, boxes)
	b.keeps = true
	if _, err := build(`{"identity":"base","form":"image"}`); err == nil || !strings.Contains(err.Error(), "did not put into the store") {
		t.Errorf("got %v", err)
	}
}

// TestTheUserOfABoxIsMadeByItsStack, where the start image has none of the name.
func TestTheUserOfABoxIsMadeByItsStack(t *testing.T) {
	const document = "repo: acme/app\n" +
		"src: {source: {description: d, oci: 'docker.io/library/debian:slim', os: deb}}\n" +
		"deb: {os: {description: d, family: debian, package_manager: apt, BASE init: {container: sup, system: sup}}}\n" +
		"sup: {init: {description: d, format: supervisord, unit_dir: /etc/supervisor/conf.d}}\n" +
		"web: {description: d, from: src, USER step: [{run: r, command: 'echo NAME', guard: {creates: /a}}]}\n"
	for _, c := range []struct{ base, user, name, want string }{
		{"base_user: ada,", "", "${USER} ${HOME} ${UID} ${GID}", "echo ada /home/of-ada 1000 100"},
		{"base_user: eve,", "user: {eve: {uid: 7}},", "${USER} ${HOME} ${UID}", "echo eve /home/eve 7"},
		{"base_user: eve,", "user: {eve: {}},", "${UID}", "the account eve has none until"},
		{"base_user: eve,", "", "${HOME}", "no candy of the stack makes one"},
		{"", "", "${USER}", "names no `base_user`"},
		{"", "", "${ARCH} ${BUILD_ARCH}", "echo " + runtime.GOARCH + " " + buildArch[runtime.GOARCH]},
	} {
		b, _, build := bakery(t, strings.NewReplacer("BASE", c.base, "USER ", c.user+" ", "NAME", c.name).Replace(document))
		_, err := build(`{"identity":"web","form":"image"}`)
		got := fmt.Sprint(err)
		if err == nil {
			got = actions(t, b.built[0].Ir)
		}
		if !strings.Contains(got, c.want) {
			t.Errorf("%+v: got %s", c, got)
		}
	}
}

// TestAnArtifactIsADirectoryNobodyChanges (D-PROTO-28): the same one each time, read-only, and entered by the user alone.
func TestAnArtifactIsADirectoryNobodyChanges(t *testing.T) {
	_, _, build := bakery(t, boxes)
	made, err := build(`{"identity":"base","form":"image"}`)
	if err != nil {
		t.Fatal(err)
	}
	ctx, header := asking(t, servingPlugin{Key: "driver@v1", Provide: []spec.Key{"driver:x"}}, "driver:x", "")
	dir, err := hostArtifactRow(ctx, made.Artifact.Digest, header)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := hostArtifactRow(ctx, made.Artifact.Digest, header); err != nil || again != dir {
		t.Errorf("then %s, %v, and first %s", again, err, dir)
	}
	above, err := os.Stat(filepath.Dir(string(dir)))
	if err != nil || above.Mode().Perm() != 0o700 {
		t.Errorf("above it: %v, %v", above.Mode(), err)
	}
	err = filepath.WalkDir(string(dir), func(at string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err == nil && info.Mode().Perm()&0o222 != 0 {
			t.Errorf("%s can be written: %v", at, info.Mode())
		}
		return err
	})
	if err != nil {
		t.Error(err)
	}
	var said *callerror.Error
	if _, err := hostArtifactRow(ctx, "sha256:"+spec.Digest(strings.Repeat("0", 64)), header); !errors.As(err, &said) || said.Said.Code != "not_found" {
		t.Errorf("an artifact the store has not: %v", err)
	}
	if _, err := hostPutArtifact(ctx, dir, header); !errors.As(err, &said) || said.Said.Code != "unmet" {
		t.Errorf("a `put` in a call that makes none: %v", err)
	}
	id, file := t.Name()+" makes", filepath.Join(t.TempDir(), "file")
	recordCoreCall(id, hostCoreCall{Key: "driver:x", Context: inTheProject(t), Artifact: made.Artifact.Digest, Holding: filepath.Join(file, "holding")})
	t.Cleanup(func() { forgetCoreCall(id) })
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := hostPutArtifact(ctx, dir, fmt.Appendf(nil, `{"call_id":%q}`, id)); err == nil || errors.As(err, &said) && said.Said.Code == "invalid" {
		t.Errorf("a store that cannot be written is no fault of the directory: %v", err)
	}
}

// TestADirectoryThatHoldsNoArtifactIsInvalid (D-PROTO-29), and the store has nothing of it.
func TestADirectoryThatHoldsNoArtifactIsInvalid(t *testing.T) {
	t.Setenv("CHARLY_CACHE_HOME", t.TempDir())
	key := "sha256:" + spec.Digest(strings.Repeat("1", 64))
	knowCaller(t, servingPlugin{Key: "candy@v1", Provide: []spec.Key{"kind:candy"}})
	recordCoreCall(t.Name(), hostCoreCall{Key: "kind:candy", Context: inTheProject(t), Artifact: key, Holding: t.TempDir()})
	t.Cleanup(func() { forgetCoreCall(t.Name()) })
	ctx, header := withHostCaller(t.Context(), "candy@v1"), fmt.Appendf(nil, `{"call_id":%q}`, t.Name())
	var said *callerror.Error
	if _, err := hostPutArtifact(ctx, spec.Directory(t.TempDir()), header); !errors.As(err, &said) || said.Said.Code != "invalid" {
		t.Errorf("got %v", err)
	}
	if _, err := hostArtifactRow(ctx, key, header); !errors.As(err, &said) || said.Said.Code != "not_found" {
		t.Errorf("the store has it: %v", err)
	}
}

// TestABuildThatFailedRunsAgain: what it had put into the store already is no artifact of the box (D-PROTO-29).
func TestABuildThatFailedRunsAgain(t *testing.T) {
	b, _, build := bakery(t, boxes+"one: {description: d, from: src, entrypoint: [/one]}\n")
	b.fails = 1
	if _, err := build(`{"identity":"one","form":"image"}`); err == nil || !strings.Contains(err.Error(), "the build ends here") {
		t.Fatalf("got %v", err)
	}
	// What the failed call put is no artifact of the box: a call that puts nothing does not come by it.
	b.keeps = true
	if _, err := build(`{"identity":"one","form":"image"}`); err == nil || !strings.Contains(err.Error(), "did not put into the store") {
		t.Fatalf("got %v", err)
	}
	b.keeps = false
	for range 2 {
		if _, err := build(`{"identity":"one","form":"image"}`); err != nil {
			t.Fatal(err)
		}
	}
	if len(b.built) != 3 {
		t.Errorf("it was built %d times, want three: two that failed and one that did not", len(b.built))
	}
	cache, err := storeroot.Dir(storeroot.RootCache)
	if err != nil {
		t.Fatal(err)
	}
	if left, err := filepath.Glob(filepath.Join(cache, "build-*")); err != nil || len(left) != 0 {
		t.Errorf("the builds left %v, %v", left, err)
	}
}

// TestADownloadThatCannotBeHadIsUnavailable, as a registry that cannot be reached is.
func TestADownloadThatCannotBeHadIsUnavailable(t *testing.T) {
	_, _, build := bakery(t, boxes+"one: {description: d, from: src, file: {/x: {download: {url: 'https://127.0.0.1:1/x'}}}}\n")
	var said *callerror.Error
	if _, err := build(`{"identity":"one","form":"image"}`); !errors.As(err, &said) || said.Said.Code != "unavailable" || !strings.Contains(string(said.Said.Message), "download: ") {
		t.Errorf("got %v", err)
	}
}

// TestAUserOfAnOverrideIsAnAccountOfTheBox (D-SRC-2): its home is known before the build makes it.
func TestAUserOfAnOverrideIsAnAccountOfTheBox(t *testing.T) {
	document := strings.Replace(boxes, "base_user: ada", "base_user: eve", 1)
	document = strings.Replace(document, "os_override: {debian: {package: [of-debian]}", "os_override: {debian: {package: [of-debian], user: {eve: {}}}", 1)
	b, _, build := bakery(t, document)
	if _, err := build(`{"identity":"web","form":"image"}`); err != nil {
		t.Fatal(err)
	}
	if got := actions(t, b.built[0].Ir); !strings.Contains(got, `"path":"/home/eve/a"`) {
		t.Errorf("got %s", got)
	}
}

// TestOnlyWhatAnAuthorWroteReplacesAWrittenValue (D-SRC-2, D-SCH-7): the value that a schema fills in for a later
// candy replaces no value of an earlier one, in the actions and in the labels.
func TestOnlyWhatAnAuthorWroteReplacesAWrittenValue(t *testing.T) {
	document := strings.Replace(boxes, "tool:\n  description: d\n",
		"tool:\n  description: d\n  service: {s: {exec: x, restart: never}}\n  mount: {m: {path: /a, lease: shared}}\n", 1)
	document = strings.Replace(document, "base: {description: d, from: src, require: [tool], ",
		"base: {description: d, from: src, require: [tool], service: {s: {env: {K: v}}}, mount: {m: {path: /b}}, ", 1)
	b, _, build := bakery(t, document)
	if _, err := build(`{"identity":"web","form":"image"}`); err != nil {
		t.Fatal(err)
	}
	ir := actions(t, b.built[0].Ir)
	data, err := json.Marshal(b.built[0].Label)
	if err != nil {
		t.Fatal(err)
	}
	label := string(data)
	if want := `"restart":"never"`; !strings.Contains(ir, want) {
		t.Errorf("no %s in the actions %s", want, ir)
	}
	for _, want := range []string{`"restart":"never"`, `"lease":"shared"`} {
		if !strings.Contains(label, want) {
			t.Errorf("no %s in the labels %s", want, label)
		}
	}
}
