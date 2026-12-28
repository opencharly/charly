package registry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cuelabs.dev/go/oci/ociregistry"
	"cuelabs.dev/go/oci/ociregistry/ociserver"
)

// logins has the user's container logins say only what is given: the file of Docker and the one of Podman.
func logins(t *testing.T, docker, podman string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("DOCKER_AUTH_CONFIG", "")
	t.Setenv("DOCKER_CONFIG", dir)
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
		from := Images{Store: newStore(t), Registry: func(host string) (ociregistry.Interface, error) { return client(host, server.Client().Transport) }}
		return from.Fetch(context.Background(), host+"/"+repo+":1", amd64)
	}

	logins(t, "", "")
	if key, err := fetch(); err == nil || !strings.Contains(err.Error(), host+"/"+repo) {
		t.Errorf("without a login: %q, %v; the error has to name the repository", key, err)
	}
	logins(t, "", `{"auths": {"`+host+`": `+adaPassword+`}}`)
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
		logins(t, c.docker, c.podman)
		login, err := loginsOfUser()
		if err != nil {
			t.Fatal(err)
		}
		if entry, err := login.EntryForRegistry(dockerHub); err != nil || entry.Username != c.user {
			t.Errorf("a login %s: %q, %v, want %q", c.name, entry.Username, err, c.user)
		}
	}
	logins(t, "no JSON", "")
	if _, err := At("docker.io"); err == nil {
		t.Error("a file of logins that cannot be read is no error")
	}
}
