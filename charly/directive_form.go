package main

import (
	"fmt"
	"strings"
)

// directiveForms shows each directive in the form DESIGN gives it, for the error of one in another form: no `migrate`
// rewrites a directive of a project, a person does (D-SCH-5). TestEveryDirectiveShowsItsForm holds them to the schema.
var directiveForms = map[string]string{
	"repo":          "repo: acme/shop",
	"plugin":        "plugin:\n  tool: \"@github.com/acme/plugin-tool:v2026.361.0312\"",
	"import":        "import:\n  shop: \"@github.com/acme/shop:v2026.361.0312\"\n  tools: {path: ../tools}",
	"discover":      "discover: [candy, box]",
	"default":       "default:\n  placement: {priority: high}",
	"driver":        "driver: {pod: podman}",
	"resource":      "resource:\n  graphics:\n    gpu: {vendor: nvidia}",
	"local_install": "local_install: true",
	"section":       "section:\n  clean: {budget: 20GB}",
	"port_range":    "port_range: {from: 40000, to: 49999}",
}

// otherForm is the error of a directive that is not in its form, with the form to write.
func otherForm(word string, err error) error {
	return fmt.Errorf("%w; write `%s:` in this form:\n  %s", err, word, strings.ReplaceAll(directiveForms[word], "\n", "\n  "))
}
