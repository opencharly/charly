package schema

import "github.com/opencharly/spec/schema"

// Report what this host lacks.
//
// It names each OS package that a plugin needs and this host does not have, and installs none.
#DoctorSubcommand: schema.#CommandRow & {deadline: "10m", argument: #DoctorArgument}

#DoctorArgument: {}
