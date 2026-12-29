package registry

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"cuelabs.dev/go/oci/ociregistry"
	"cuelabs.dev/go/oci/ociregistry/ociserver"
	v1 "github.com/opencontainers/image-spec/specs-go/v1"
)

// loggedIn has the user's container logins say only what is given: the file of Docker and the one of Podman.
func loggedIn(t *testing.T, docker, podman string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("DOCKER_AUTH_CONFIG", "")
	t.Setenv("REGISTRY_AUTH_FILE", "")
	t.Setenv("DOCKER_CONFIG", dir)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", dir)
	for name, content := range map[string]string{"config.json": docker, "containers/auth.json": podman} {
		if content == "" {
			continue
		}
		at := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

const adaPassword = `{"auth": "YWRhOnB3"}` // ada:pw

// TestARegistryIsAskedWithTheLoginOfTheUser: a registry that gives its images only to who logs in (D-REF-11).
func TestARegistryIsAskedWithTheLoginOfTheUser(t *testing.T) {
	images := newServer(t)
	want := images.image("1", layer(t, "gzip", "a", "a"))
	serve := ociserver.New(images, nil)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, password, _ := r.BasicAuth(); user != "ada" || password != "pw" {
			w.Header().Set("WWW-Authenticate", `Basic realm="images"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		serve.ServeHTTP(w, r)
	}))
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "https://")
	fetch := func() (string, error) {
		from := Images{Store: newStore(t), Registry: func(host, repository string) (ociregistry.Interface, error) {
			return client(host, repository, server.Client().Transport)
		}}
		return from.Fetch(context.Background(), host+"/"+repo+":1", amd64)
	}

	loggedIn(t, "", "")
	if key, err := fetch(); err == nil || !strings.Contains(err.Error(), host+"/"+repo) {
		t.Errorf("without a login: %q, %v; the error has to name the repository", key, err)
	}
	loggedIn(t, "", `{"auths": {"`+host+`": `+adaPassword+`}}`)
	if key, err := fetch(); err != nil || key != string(want) {
		t.Errorf("with a login: %q, %v, want %s", key, err, want)
	}
}

// TestALoginAtDockerHub: Docker and Podman each write it under a name of their own, and neither is the host that answers.
func TestALoginAtDockerHub(t *testing.T) {
	for _, c := range []struct{ name, docker, podman, user string }{
		{name: "none"},
		{name: "of Docker", docker: `{"auths": {"https://index.docker.io/v1/": ` + adaPassword + `}}`, user: "ada"},
		{name: "of Podman", podman: `{"auths": {"docker.io": ` + adaPassword + `}}`, user: "ada"},
		{name: "at another registry", podman: `{"auths": {"ghcr.io": ` + adaPassword + `}}`},
	} {
		loggedIn(t, c.docker, c.podman)
		login, err := loginsFor("docker.io", repo)
		if err != nil {
			t.Fatal(err)
		}
		if entry, err := login.EntryForRegistry(dockerHub); err != nil || entry.Username != c.user {
			t.Errorf("a login %s: %q, %v, want %q", c.name, entry.Username, err, c.user)
		}
	}
	loggedIn(t, "", "")
	var asked string
	registry, err := client("docker.io", repo, roundTrip(func(r *http.Request) (*http.Response, error) {
		asked = r.URL.Host
		return nil, errors.New("asked")
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := registry.GetTag(t.Context(), repo, "slim"); err == nil || asked != dockerHub {
		t.Errorf("Docker Hub is asked at %q, want %q: %v", asked, dockerHub, err)
	}
	loggedIn(t, "no JSON", "")
	if _, err := At("docker.io", repo); err == nil {
		t.Error("a file of logins that cannot be read is no error")
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestTheNearestLoginStands: Podman keeps logins for parts of a registry too, and REGISTRY_AUTH_FILE names its file.
func TestTheNearestLoginStands(t *testing.T) {
	const file = `{"auths": {"example.org": {"auth": "YWxsOnB3"}, "example.org/team": {"auth": "dGVhbTpwdw=="}, "example.org/team/box": {"auth": "Ym94OnB3"}}}`
	user := func(host, repository, of string) string {
		t.Helper()
		login, err := loginsFor(host, repository)
		if err != nil {
			t.Fatal(err)
		}
		entry, err := login.EntryForRegistry(of)
		if err != nil {
			t.Fatal(err)
		}
		return entry.Username
	}
	loggedIn(t, "", file)
	for repository, want := range map[string]string{"team/box": "box", "team/other/box": "team", "team": "team", "teams/box": "all", "box": "all"} {
		if got := user("example.org", repository, "example.org"); got != want {
			t.Errorf("%s is asked for as %q, want %q", repository, got, want)
		}
	}
	if got := user("example.org", "team/box", "elsewhere.org"); got != "" {
		t.Errorf("another host gets the login of %q", got)
	}

	at := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(at, []byte(`{"auths": {"example.org": `+adaPassword+`}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REGISTRY_AUTH_FILE", at)
	if got := user("example.org", "team/box", "example.org"); got != "ada" {
		t.Errorf("with REGISTRY_AUTH_FILE it is asked for as %q", got)
	}
	t.Setenv("REGISTRY_AUTH_FILE", at+".gone")
	if _, err := loginsFor("example.org", "box"); err == nil || !strings.Contains(err.Error(), "REGISTRY_AUTH_FILE") {
		t.Errorf("a file that is not there: %v", err)
	}
}

// TestACredentialHelperIsAsked for a registry and for Docker Hub by the name Docker gives it, and one that is missing
// is an error where the file names it for the registry.
func TestACredentialHelperIsAsked(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\nread -r name\ncase \"$name\" in */*/*/*) ;; */*) exit 9 ;; esac\nprintf '{\"Username\":\"%s\",\"Secret\":\"pw\"}' \"$name\"\n"
	if err := os.WriteFile(filepath.Join(bin, "docker-credential-here"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	for _, c := range []struct{ file, host, want string }{
		{`{"credsStore": "here"}`, "example.org", "example.org"},
		{`{"credHelpers": {"example.org": "here"}}`, "example.org", "example.org"},
		{`{"credHelpers": {"https://index.docker.io/v1/": "here"}}`, "docker.io", dockerHubLogin},
		{`{"credHelpers": {"example.org": "nowhere"}}`, "example.org", "helper not found"},
	} {
		loggedIn(t, c.file, "")
		login, err := loginsFor(c.host, "team/box")
		if err != nil {
			t.Fatal(err)
		}
		entry, err := login.EntryForRegistry(login.host)
		if got := entry.Username; got != c.want && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s at %s: %q, %v, want %q", c.file, c.host, got, err, c.want)
		}
	}
}

// TestAPrivateImageLive fetches an image from a registry that gives it to no stranger, with the logins of the user.
func TestAPrivateImageLive(t *testing.T) {
	name := os.Getenv("CHARLY_TEST_PRIVATE_IMAGE")
	if name == "" {
		t.Skip("no private image: set CHARLY_TEST_PRIVATE_IMAGE to one the container logins of this user give")
	}
	platform := v1.Platform{OS: "linux", Architecture: runtime.GOARCH}
	key, err := Images{Store: newStore(t), Registry: At}.Fetch(t.Context(), name, platform)
	if err != nil {
		t.Fatal(err)
	}
	loggedIn(t, "", "")
	if other, err := (Images{Store: newStore(t), Registry: At}).Fetch(t.Context(), name, platform); err == nil || !strings.Contains(err.Error(), name) {
		t.Errorf("a stranger gets %q, %v; the image is %s", other, err, key)
	}
}

// TestALoginThatPodmanKeeps over a restart is one too (D-REF-11).
func TestALoginThatPodmanKeeps(t *testing.T) {
	loggedIn(t, "", "")
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	at := filepath.Join(config, "containers", "auth.json")
	if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
		t.Fatal(err)
	}
	for content, want := range map[string]string{`{"auths": {"example.org": ` + adaPassword + `}}`: "ada", "no JSON": ""} {
		if err := os.WriteFile(at, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		login, err := loginsFor("example.org", repo)
		if want == "" {
			if err == nil || !strings.Contains(err.Error(), at) {
				t.Errorf("a file that cannot be read: %v", err)
			}
			continue
		}
		if entry, err2 := login.EntryForRegistry("example.org"); err != nil || err2 != nil || entry.Username != want {
			t.Errorf("got %q, %v, %v", entry.Username, err, err2)
		}
	}
}

// TestPodmanKeepsLoginsInTheHome where XDG_CONFIG_HOME names none, and a file that cannot be read is an error.
func TestPodmanKeepsLoginsInTheHome(t *testing.T) {
	loggedIn(t, "", "")
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", home)
	at := filepath.Join(home, ".config", "containers", "auth.json")
	if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(at, []byte(`{"auths": {"example.org": `+adaPassword+`}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	login, err := loginsFor("example.org", repo)
	if entry, err2 := login.EntryForRegistry("example.org"); err != nil || err2 != nil || entry.Username != "ada" {
		t.Errorf("got %q, %v, %v", entry.Username, err, err2)
	}
	if err := errors.Join(os.Remove(at), os.Mkdir(at, 0o700)); err != nil {
		t.Fatal(err)
	}
	if _, err := loginsFor("example.org", repo); err == nil || !strings.Contains(err.Error(), at) {
		t.Errorf("got %v", err)
	}
}
