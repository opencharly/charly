package registry

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"

	"cuelabs.dev/go/oci/ociregistry"
	"cuelabs.dev/go/oci/ociregistry/ociauth"
	"cuelabs.dev/go/oci/ociregistry/ociclient"
)

const (
	// dockerHub is the host that answers for docker.io, and dockerHubLogin the name Docker gives a login there.
	dockerHub      = "registry-1.docker.io"
	dockerHubLogin = "https://index.docker.io/v1/"
)

// At is the registry at a host, for one repository of it, asked with the access the user's own container logins give
// (D-REF-11).
func At(host, repository string) (ociregistry.Interface, error) { return client(host, repository, nil) }

func client(host, repository string, transport http.RoundTripper) (ociregistry.Interface, error) {
	logins, err := loginsFor(host, repository)
	if err != nil {
		return nil, err
	}
	if host == "docker.io" {
		host = dockerHub
	}
	return ociclient.New(host, &ociclient.Options{Transport: ociauth.NewStdTransport(ociauth.StdTransportParams{Config: logins, Transport: transport})})
}

// logins are the container logins of the user for one repository.
type logins struct {
	files []*ociauth.ConfigFile
	host  string   // that answers for the registry
	names []string // that the login may have, the nearest to the repository first
}

func loginsFor(host, repository string) (logins, error) {
	l := logins{host: host}
	for at := repository; at != "." && at != "/"; at = path.Dir(at) { // Podman keeps a login for a part of a registry
		l.names = append(l.names, host+"/"+at)
	}
	l.names = append(l.names, host)
	if host == "docker.io" {
		l.host, l.names = dockerHub, append(l.names, dockerHubLogin)
	}
	if at := os.Getenv("REGISTRY_AUTH_FILE"); at != "" { // the file Podman reads in place of its own
		content, err := os.ReadFile(at)
		if err != nil {
			return l, fmt.Errorf("REGISTRY_AUTH_FILE: %w", err)
		}
		file, err := ociauth.LoadWithEnv(credentialHelper, []string{"DOCKER_AUTH_CONFIG=" + string(content)})
		if err != nil {
			return l, fmt.Errorf("REGISTRY_AUTH_FILE: %w", err)
		}
		l.files = append(l.files, file)
	}
	file, err := ociauth.Load(credentialHelper)
	l.files = append(l.files, file)
	if err != nil {
		return l, err
	}
	kept, err := podmanKeeps()
	if kept != nil {
		l.files = append(l.files, kept)
	}
	return l, err
}

// podmanKeeps are the logins Podman keeps over a restart of the host, if it has a file of them.
func podmanKeeps() (*ociauth.ConfigFile, error) {
	config := os.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, nil // a user without a home keeps none
		}
		config = path.Join(home, ".config")
	}
	at := path.Join(config, "containers", "auth.json")
	content, err := os.ReadFile(at)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var file *ociauth.ConfigFile
	if err == nil {
		file, err = ociauth.LoadWithEnv(credentialHelper, []string{"DOCKER_AUTH_CONFIG=" + string(content)})
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", at, err)
	}
	return file, nil
}

// credentialHelper asks a program that keeps logins. It keeps them for whole registries only.
func credentialHelper(helper, name string) (ociauth.ConfigEntry, error) {
	if name != dockerHubLogin && strings.Contains(name, "/") {
		return ociauth.ConfigEntry{}, ociauth.ErrHelperNotFound
	}
	return ociauth.ExecHelper(helper, name)
}

// EntryForRegistry is the login for the repository. Another host than its registry gets none.
func (l logins) EntryForRegistry(host string) (ociauth.ConfigEntry, error) {
	none := ociauth.ConfigEntry{}
	if host != l.host {
		return none, nil
	}
	for _, file := range l.files {
		for _, name := range l.names {
			entry, err := file.EntryForRegistry(name)
			if err != nil || entry != none {
				return entry, err
			}
		}
	}
	return none, nil
}
