package schema

import "github.com/opencharly/spec/schema"

// #Source — what a box, a deployment or a volume starts from that no recipe of the load makes: exactly one
// origin (D-SRC-1), and the `os` it provides (D-SRC-2).
#Source: or([for _, a in #SourceAlt {a}])
#SourceAlt: {
	oci:       {oci!: #ImageRef, #SourceFields...}
	disk:      {disk!: schema.#Download, #SourceFields...}
	iso:       {iso!: #SourceIso, #SourceFields...}
	bootstrap: {bootstrap!: #SourceBootstrap, #SourceFields...}
}

// `os` is required where a box, `pod`, `vm` or `agent` starts from the source, which a rule checks (D-VAL-19).
#SourceFields: {description!: schema.#Text, os?: schema.#Ref @ref(os)}

// #ImageRef — a repository with its registry, and a tag or a digest. No other field of a document holds one (D-SRC-3).
#ImageRef: =~"^[a-z0-9.-]+(:[0-9]+)?/[a-z0-9._/-]+(:[A-Za-z0-9._-]+)?(@sha256:[0-9a-f]{64})?$"

// `config` is the installer's own answer file, which only that installer can check (S10).
#SourceIso: {schema.#Download..., config?: schema.#Opaque}

#SourceBootstrap: {builder!: schema.#Ref @ref(builder), package?: schema.#PackageSet}
