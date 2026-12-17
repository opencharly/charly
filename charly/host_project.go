package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/spec"
)

// host_project.go — the project identity a core-initiated call carries in its call header
// (D-PROTO-12: the call header's project digest) and the project membership D-ROLE-7 checks for a
// relayed kind method.

// projectDigestForDir is the digest of the project's root document (charly.yml), the one
// file every project load reads first. A missing or unreadable root document yields "".
func projectDigestForDir(dir string) string {
	if dir == "" {
		dir = "."
	}
	data, err := os.ReadFile(filepath.Join(dir, "charly.yml"))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func setActiveProjectDigest(digest string) {
	hostAuthMu.Lock()
	defer hostAuthMu.Unlock()
	activeProjectDigest = digest
}

func currentProjectDigest() string {
	hostAuthMu.RLock()
	digest := activeProjectDigest
	hostAuthMu.RUnlock()
	if digest != "" {
		return digest
	}
	if wd, err := os.Getwd(); err == nil {
		return projectDigestForDir(wd)
	}
	return ""
}

// projectDeployKinds maps each deployment identity to its kind word (the node's target, else
// its kind field) across the project and its namespaces.
func projectDeployKinds(uf *spec.UnifiedFile) map[string]string {
	out := map[string]string{}
	seen := map[*spec.UnifiedFile]bool{}
	var walk func(prefix string, u *spec.UnifiedFile)
	walk = func(prefix string, u *spec.UnifiedFile) {
		if u == nil || seen[u] {
			return
		}
		seen[u] = true
		for name, node := range u.Deploy {
			kind := node.Target
			if kind == "" {
				kind = node.Kind
			}
			if kind != "" {
				out[prefix+name] = kind
				if prefix != "" {
					out[name] = kind
				}
			}
		}
		for ns, child := range u.Namespaces {
			walk(prefix+ns+".", child)
		}
	}
	walk("", uf)
	return out
}

// projectNodeResolved looks a node identity up in a materialized project and returns its
// #Resolved value: the node's kind word, the digest of its body bytes, and the body as #Opaque.
func projectNodeResolved(uf *spec.UnifiedFile, identity string) (spec.Resolved, bool, error) {
	kind, raw, ok := findProjectNode(uf, identity, "")
	if !ok {
		return spec.Resolved{}, false, nil
	}
	var value spec.Opaque
	if err := json.Unmarshal(raw, &value); err != nil {
		return spec.Resolved{}, false, err
	}
	valueBytes, err := json.Marshal(value)
	if err != nil {
		return spec.Resolved{}, false, err
	}
	digest, err := storekit.DigestOf(valueBytes)
	if err != nil {
		return spec.Resolved{}, false, err
	}
	return spec.Resolved{Kind: spec.Word(kind), Digest: spec.Digest(digest), Value: value}, true, nil
}

func findProjectNode(uf *spec.UnifiedFile, identity, prefix string) (string, json.RawMessage, bool) {
	if uf == nil {
		return "", nil, false
	}
	name := identity
	if prefix != "" {
		if len(identity) <= len(prefix) || identity[:len(prefix)] != prefix {
			name = ""
		} else {
			name = identity[len(prefix):]
		}
	}
	if name != "" {
		if raw, ok := uf.Candy[name]; ok {
			return "candy", raw, true
		}
		if _, ok := uf.Box[name]; ok {
			raw, err := json.Marshal(uf.Box[name])
			if err != nil {
				return "", nil, false
			}
			return "candy", raw, true
		}
		if node, ok := uf.Deploy[name]; ok {
			raw, err := json.Marshal(node)
			if err != nil {
				return "", nil, false
			}
			kind := node.Target
			if kind == "" {
				kind = node.Kind
			}
			if kind == "" {
				kind = "deploy"
			}
			return kind, raw, true
		}
		for kind, nodes := range uf.PluginKinds {
			if raw, ok := nodes[name]; ok {
				return kind, raw, true
			}
		}
	}
	for ns, child := range uf.Namespaces {
		if kind, raw, ok := findProjectNode(child, identity, prefix+ns+"."); ok {
			return kind, raw, true
		}
	}
	return "", nil, false
}
