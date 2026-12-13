package main

import "testing"

// namespacedCandy is a candy whose `default:` sets one env value.
func namespacedCandy(name, key string) string {
	return name + ":\n  candy:\n    description: " + name + "\n    plan:\n      - run: echo " + name +
		"\n    default:\n      env: {" + key + ": " + name + "}\n"
}

// TestLinkNodeDefaults_ImportedBox proves a deployment of a box in an imported namespace takes the
// `default:` of that box's candies (D-DEF-3, D-VAL-9), each reference resolved in the project that
// writes it: `own` is a candy of the imported project and `low` one of the project it imports in
// turn, reached by a nested namespace. A second mount of that project, read after the first,
// resolves too.
func TestLinkNodeDefaults_ImportedBox(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "base/charly.yml", namespacedCandy("low", "FROM_BASE")+`root:
  candy:
    base: quay.io/fedora/fedora:43
    candy: [low]
`)
	writeFixture(t, root, "repo/charly.yml", "import:\n  - base: ../base/charly.yml\n"+namespacedCandy("own", "FROM_CANDY")+`app:
  candy:
    base: quay.io/fedora/fedora:43
    candy: [own]
`)
	writeFixture(t, root, "charly.yml", `import:
  - repo: ./repo/charly.yml
  - again: ./base/charly.yml
one:
  pod:
    image: repo.app
two:
  pod:
    image: again.root
three:
  pod:
    image: repo.base.root
`)
	uf, _, err := LoadUnified(root)
	if err != nil {
		t.Fatalf("LoadUnified: %v", err)
	}
	one, two := uf.Deploy["one"].Env, uf.Deploy["two"].Env
	if one["FROM_CANDY"] != "own" || one["FROM_BASE"] != "" {
		t.Errorf("repo.app env = %v, want only its own candy's default", one)
	}
	for name, env := range map[string]map[string]string{"again.root": two, "repo.base.root": uf.Deploy["three"].Env} {
		if env["FROM_BASE"] != "low" || env["FROM_CANDY"] != "" {
			t.Errorf("%s env = %v, want only that box's candy default", name, env)
		}
	}
}
