package schema

import "github.com/opencharly/spec/schema"

// End a running deployment.
// What is on its disk stays, and `charly start` runs it again.
#StopSubcommand: schema.#CommandRow & {
	deadline: "10m"
	mutates:  true
	argument: #StopArgument
	place: ["deployment"]
}
#StopArgument: {
	// The deployment to end. One written inside another has both names: `web.db`.
	deployment!: schema.#Ref @ref(pod, vm, kubernetes, local, agent, volume)
}
