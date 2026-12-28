package schema

import "github.com/opencharly/spec/schema"

// Say what the store on this machine holds, and how large it is.
// The store has every repository, plugin and result that charly keeps, and the next command takes it from there.
#CacheSubcommand: schema.#CommandRow & {
	deadline: "5m"
	argument: #CacheArgument
}
#CacheArgument: {} // the command takes no argument

// #CacheReport is what `charly cache --format json` writes.
#CacheReport: {
	directory!: schema.#Directory
	entry!: {[schema.#Text]: schema.#Count} // how many entries there are of each media type, which says what an entry is
	content!:  #CacheAmount // all of it
	unneeded!: #CacheAmount // the part that is left over: no entry has it any more
}

// How many files of the store, and their size.
#CacheAmount: {
	file!: #CacheNumber
	byte!: #CacheNumber
}

#CacheNumber: int & >=0 // an empty store has 0 files, which #Count of the contract refuses
