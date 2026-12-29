package schema

import "github.com/opencharly/spec/schema"

// Run a stopped deployment again.
// It has the disk it had when it was stopped.
#StartSubcommand: schema.#CommandRow & {
	deadline: "10m"
	mutates:  true
	argument: #StartArgument
	place: ["deployment"]
}
#StartArgument: {
	// The deployment to start. One written inside another has both names: `web.db`.
	deployment!: schema.#Ref @ref(pod, vm, kubernetes, local, agent, volume)
}
