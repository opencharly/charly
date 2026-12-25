package schema

import "github.com/opencharly/spec/schema"

// #Builder — what fills a root filesystem, or builds the packages of a manager that runs while a box is built
// (D-IR-7). A builder does exactly one of the two (D-PLUG-2).
#Builder: or([for _, a in #BuilderAlt {a}])
#BuilderAlt: {
	bootstrap: {bootstrap!: #BuilderBootstrap, #BuilderFields...}
	manager:   {manager!: #BuilderManager, #BuilderFields...}
}
#BuilderFields: {description!: schema.#Text}

// #BuilderBootstrap — `command` fills /rootfs. It runs in `box`, or on the build host without one.
#BuilderBootstrap: {command!: schema.#Text, box?: schema.#Ref @ref(box)}

// #BuilderManager — for each manager, the box its packages are built in.
#BuilderManager: {[schema.#BuildManager]: schema.#Ref @ref(box)}
