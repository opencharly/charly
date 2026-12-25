package schema

import "github.com/opencharly/spec/schema"

// #Content — what a candy installs; an `os_override` overrides the same shape.
#Content: {
	package?:      schema.#PackageSet                 // D-CANDY-2: names, never a map
	package_repo?: {[schema.#Name]: schema.#PackageRepo}
	file?:         {[schema.#AbsPath]: schema.#File}
	path_append?:  [...schema.#AbsPath]
	var?:          {[=~"^[A-Z_][A-Z0-9_]*$"]: string} // the candy's variables, for `${NAME}` in a step, a path or a download URL (D-SCH-7)
	service?:      {[schema.#Name]: schema.#Service}
	user?:         {[schema.#Name]: schema.#User}
	mount?:        {[schema.#Name]: #MountPoint}
	export?:       {[schema.#Name]: #Export}
}

// #MountPoint — a place in the box where a volume is mounted: the lease mode a writer takes, whether this box
// writes it, and how its volume is filled. Which volume it is, is the deployment's (D-VOL-1).
#MountPoint: {
	path!:    schema.#GuestPath
	lease:    *"exclusive" | schema.#LeaseModeWord // D-VOL-6: one writer unless the box declares concurrent writers safe
	writable: *true | bool
	pull?:    [...schema.#Pull]                    // D-PULL-1
}

// #Export — a file of the box that a host may take.
#Export: {path!: schema.#AbsPath, mode?: schema.#FileMode}
