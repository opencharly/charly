package schema

import "github.com/opencharly/spec/schema"

// #VolumeKind — a volume is created where it is written, and never connected to (D-NEST-2).
#VolumeKind: {create: #VolumeFields, top: ["create"]}

// #VolumeFields — the volume itself, with its own lifecycle (D-VOL-5). `from` fills it once, `pull` fills what is
// missing; an `external` volume is mounted, never created, filled or removed.
#VolumeFields: {
	from?:    schema.#Ref @ref(source, box, volume) // without it the volume starts empty (D-VOL-7)
	type:     *"bind" | schema.#VolumeBackingWord // a directory under the data root unless placed otherwise (D-VOL-3)
	host?:    schema.#HostPath
	config?:  schema.#Opaque // S10: the backing's own options
	lease?:   schema.#LeaseModeWord // only tightens the lease of the mount points (D-VOL-6)
	external: *false | bool
	pull?: [...schema.#Pull]
}
