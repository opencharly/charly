package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/opencharly/charly/charly/internal/stage"
	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

const capabilitySource = "src: {source: {url: 'https://example.com/x'}}\nplain: {description: d, from: src}\n"

// TestADeploymentHasTheNeedsAndUsesOfItsStack: what a deployment, its box and their candies need and use, each bound
// by the one provide the deployment sees, or left to its driver, its default or its type's owner (D-CAP-3, D-CAP-4,
// D-CAP-6, D-NEST-7).
func TestADeploymentHasTheNeedsAndUsesOfItsStack(t *testing.T) {
	const needs = "web: {description: d, from: src, need: {env: {DB: {}}}}\n"
	const gives = "db: {description: d, from: src, provide: {env: {DB: {value: x}}}}\n"
	const bound = `{"need":{"type":"env","name":"DB","config":{}},"provide":{"node":"%p","config":{"value":"x"}},"deployment":"%s"}`
	const engine = `"device":{"fuse":{"exclusive":false},"tun":{"exclusive":false}},"isolation":{"userns":{}}`
	for _, c := range []struct{ name, doc, lib, of, by, bind, need, use, without, granted string }{
		{name: "a candy of the box provides it", of: "run", by: "run",
			doc:  "db: {description: d, provide: {env: {DB: {value: x}}}}\nweb: {description: d, from: src, require: [db], need: {env: {DB: {}}}}\nrun: {pod: {description: d, from: web}}\n",
			bind: bound},
		{name: "a deployment around it provides it", of: "run.in", by: "run", doc: needs + gives + "run: {pod: {description: d, from: db, in: {pod: {description: d, from: web}}}}\n", bind: bound},
		{name: "two deployments out", of: "run.mid.in", by: "run", doc: needs + gives + "run: {pod: {description: d, from: db, mid: {pod: {description: d, from: plain, in: {pod: {description: d, from: web}}}}}}\n", bind: bound},
		{name: "the node it stands beside provides it", of: "run.side", by: "run", doc: needs + gives + "run: {pod: {description: d, from: db}, side: {pod: {description: d, from: web}}}\n", bind: bound},
		{name: "another one beside the same node", of: "run.side", by: "run.other", doc: needs + gives + "run: {pod: {description: d, from: plain}, side: {pod: {description: d, from: web}}, other: {pod: {description: d, from: db}}}\n", bind: bound},
		{name: "a node beside it provides it", of: "run", by: "run.side", doc: needs + gives + "run: {pod: {description: d, from: web}, side: {pod: {description: d, from: db}}}\n", bind: bound},
		{name: "one that stands beside another provides its own", of: "run.side", by: "run.side", doc: gives + "run: {pod: {description: d, from: plain}, side: {pod: {description: d, from: db, need: {env: {DB: {}}}}}}\n", bind: bound},
		{name: "one inside a node beside does not see past that", of: "run.side.in", without: "env DB of run.side.in",
			doc: gives + "run: {pod: {description: d, from: db}, side: {pod: {description: d, from: plain, in: {pod: {description: d, from: plain, use: {env: {DB: {}}}}}}}}\n"},
		{name: "a use without a provide takes its default", of: "run", doc: "run: {pod: {description: d, from: plain, use: {env: {DB: {default: y}}}}}\n",
			bind: `{"need":{"type":"env","name":"DB","config":{"default":"y"}},"deployment":"run"}`},
		{name: "a name that is a node's too, of a type that names none", of: "run", doc: "db: {description: d, from: src}\nrun: {pod: {description: d, from: db, use: {env: {db: {default: y}}}}}\n",
			bind: `{"need":{"type":"env","name":"db","config":{"default":"y"}},"deployment":"run"}`},
		{name: "a use without either goes without", of: "run", doc: "run: {pod: {description: d, from: plain, use: {env: {DB: {}}}}}\n", without: "env DB of run"},
		{name: "the box's use goes without", of: "run", doc: "web: {description: d, from: src, use: {env: {DB: {}}}}\nrun: {pod: {description: d, from: web}}\n", without: "env DB of web"},
		{name: "one box beside itself, and inside", of: "run", doc: gives + "run: {pod: {description: d, from: db, in: {pod: {description: d, from: db}}}, side: {pod: {description: d, from: db}}}\n", need: `{` + engine + `}`},
		{name: "a parameter for each reference", of: "run", doc: "a: {description: d, from: src, need: {parameter: {size: {one_of: [s, l]}}}}\nb: {description: d, from: a, provide: {parameter: {size: {value: s}}}}\nrun: {pod: {description: d, from: b, provide: {parameter: {size: {value: l}}}}}\n"},
		{name: "two defaults, and a provide", of: "run",
			doc:  "a: {description: d, use: {env: {DB: {default: z}}}}\ndb: {description: d, from: src, require: [a], provide: {env: {DB: {value: x}}}}\nrun: {pod: {description: d, from: db, use: {env: {DB: {default: y}}}, in: {pod: {description: d, from: plain}}}}\n",
			bind: `{"need":{"type":"env","name":"DB","config":{"default":"y"}},"provide":{"node":"run","config":{"value":"x"}},"deployment":"run"}`,
			need: `{` + engine + `}`},
		{name: "a secret is its driver's", of: "run", doc: "run: {pod: {description: d, from: plain, need: {secret: {token: {}}}}}\n",
			bind: `{"need":{"type":"secret","name":"token","config":{}},"deployment":"run"}`},
		{name: "a harness is the node it names", of: "run", doc: "codex: {harness: {}}\nrun: {pod: {description: d, from: plain, need: {harness: {codex: {}}}}}\n",
			bind: `{"need":{"type":"harness","name":"codex","config":{}},"provide":{"node":"codex","config":{}},"deployment":"run"}`},
		{name: "a harness that two projects name", of: "run", lib: "codex: {harness: {}}\na: {description: d, need: {harness: {codex: {}}}}\n",
			doc:  "web: {description: d, from: src, require: [lib.a], need: {harness: {lib.codex: {}}}}\nrun: {pod: {description: d, from: web}}\n",
			bind: `{"need":{"type":"harness","name":"lib.codex","config":{}},"provide":{"node":"lib.codex","config":{}},"deployment":"run"}`},
		{name: "two harnesses of one short name", of: "run", lib: "codex: {harness: {}}\na: {description: d, default: {need: {harness: {codex: {}}}}}\n",
			doc:  "codex: {harness: {}}\nweb: {description: d, from: src, require: [lib.a]}\nrun: {pod: {description: d, from: web, need: {harness: {codex: {}}}}}\n",
			bind: `{"need":{"type":"harness","name":"codex","config":{}},"provide":{"node":"codex","config":{}},"deployment":"run"}` + "\n" + `{"need":{"type":"harness","name":"lib.codex","config":{}},"provide":{"node":"lib.codex","config":{}},"deployment":"run"}`},
		{name: "two harnesses of one short name, the project's one less specific", of: "run", lib: "codex: {harness: {}}\na: {description: d, default: {need: {harness: {codex: {}}}}}\n",
			doc:  "codex: {harness: {}}\nweb: {description: d, from: src, require: [lib.a]}\nrun: {pod: {description: d, from: web}}\ndefault: {need: {harness: {codex: {}}}}\n",
			bind: `{"need":{"type":"harness","name":"codex","config":{}},"provide":{"node":"codex","config":{}},"deployment":"run"}` + "\n" + `{"need":{"type":"harness","name":"lib.codex","config":{}},"provide":{"node":"lib.codex","config":{}},"deployment":"run"}`},
		{name: "a harness of a default, taken back by its other name", of: "run", lib: "codex: {harness: {}}\na: {description: d, default: {need: {harness: {codex: {}}}}}\n",
			doc: "web: {description: d, from: src, require: [lib.a]}\nrun: {pod: {description: d, from: web, need: {harness: {lib.codex: null}}}}\n"},
		{name: "the driver grants the others", of: "run", doc: "a: {description: d, from: src, use: {device: {tun: {}, kvm: {}}}}\nrun: {pod: {description: d, from: a, need: {device: {kvm: {}}}}}\n",
			need: `{"device":{"kvm":{"exclusive":false}}}`, use: `{"device":{"tun":{"exclusive":false}}}`, granted: "device tun of a"},
		{name: "any GPU", of: "run", doc: "run: {pod: {description: d, from: plain, need: {gpu: {}}}}\n", need: `{"gpu":{}}`},
		{name: "any GPU, without which it runs", of: "run", doc: "a: {description: d, from: src, use: {gpu: {}}}\nrun: {pod: {description: d, from: a}}\n", use: `{"gpu":{}}`, granted: "gpu  of a"},
		{name: "a GPU of one vendor is any GPU", granted: "gpu  of a", of: "run", doc: "a: {description: d, from: src, use: {gpu: {}}}\nrun: {pod: {description: d, from: a, need: {gpu: {amd: {memory: 8G}}}}}\n",
			need: `{"gpu":{"amd":{"exclusive":false,"memory":"8G"}}}`},
		{name: "any GPU, and better one of a vendor", granted: "gpu amd of run", of: "run", doc: "a: {description: d, from: src, need: {gpu: {}}}\nrun: {pod: {description: d, from: a, use: {gpu: {amd: {}}}}}\n",
			need: `{"gpu":{}}`, use: `{"gpu":{"amd":{"exclusive":false}}}`},
		{name: "no variable, and no secret", of: "run", doc: "run: {pod: {description: d, from: plain, need: {env: {}}, use: {secret: {}}}}\n"},
		{name: "a default that one writes and one does not", of: "run", doc: "a: {description: d, from: src, need: {device: {kvm: {}}}}\nrun: {pod: {description: d, from: a, need: {device: {kvm: {exclusive: false}}}}}\n",
			need: `{"device":{"kvm":{"exclusive":false}}}`},
		{name: "an endpoint has the defaults of the schema", of: "run", doc: "a: {description: d, from: src, provide: {endpoint: {q: {port: 1, protocol: http}}}}\nrun: {pod: {description: d, from: a, need: {endpoint: {q: {protocol: http}}}}}\n",
			bind: `{"need":{"type":"endpoint","name":"q","config":{"protocol":"http"}},"provide":{"node":"run","config":{"port":1,"protocol":"http","transport":"tcp"}},"deployment":"run"}`},
		{name: "a parameter is chosen at build", of: "run", doc: "a: {description: d, from: src, need: {parameter: {size: {description: d, one_of: [s, l]}}}}\nrun: {pod: {description: d, from: a}}\n"},
		{name: "a pod inside", of: "run", doc: "run: {pod: {description: d, from: plain, in: {pod: {description: d, from: plain}}}}\n", need: `{` + engine + `}`},
		{name: "a pod inside, and what it needs written", of: "run", doc: "run: {pod: {description: d, from: plain, need: {device: {fuse: {exclusive: true}}}, in: {pod: {description: d, from: plain}}}}\n",
			need: `{"device":{"fuse":{"exclusive":true},"tun":{"exclusive":false}},"isolation":{"userns":{}}}`},
		{name: "a pod inside, and a use of what it needs", of: "run", doc: "run: {pod: {description: d, from: plain, use: {device: {fuse: {exclusive: true}}}, in: {pod: {description: d, from: plain}}}}\n",
			need: `{"device":{"fuse":{"exclusive":true},"tun":{"exclusive":false}},"isolation":{"userns":{}}}`},
		{name: "a default that one use has", of: "run", doc: "a: {description: d, use: {env: {DB: {}}}}\nweb: {description: d, from: src, require: [a]}\nrun: {pod: {description: d, from: web, use: {env: {DB: {default: y}}}}}\n",
			bind: `{"need":{"type":"env","name":"DB","config":{"default":"y"}},"deployment":"run"}`},
		{name: "one default that two uses have", of: "run", doc: "a: {description: d, use: {env: {DB: {default: y}}}}\nweb: {description: d, from: src, require: [a]}\nrun: {pod: {description: d, from: web, use: {env: {DB: {default: y}}}}}\n",
			bind: `{"need":{"type":"env","name":"DB","config":{"default":"y"}},"deployment":"run"}`},
		{name: "any GPU, and only a less general step names the type", of: "run", doc: "a: {pod: {description: d, from: plain, need: {gpu: {}}}}\nb: {pod: {description: d, from: a, need: {device: {kvm: {}}}}}\nrun: {pod: {description: d, from: b}}\n",
			need: `{"device":{"kvm":{"exclusive":false}},"gpu":{}}`},
		{name: "the one name of a type taken back", of: "run", doc: "a: {pod: {description: d, from: plain, need: {gpu: {nvidia: {}}, device: {kvm: {}}}}}\nrun: {pod: {description: d, from: a, need: {gpu: {nvidia: null}, device: null}}}\n"},
		{name: "a name taken back where any was written", of: "run", doc: "a: {pod: {description: d, from: plain, need: {gpu: {}}}}\nrun: {pod: {description: d, from: a, need: {gpu: {nvidia: null}}}}\n", need: `{"gpu":{}}`},
		{name: "all needs taken back", of: "run", doc: "a: {pod: {description: d, from: plain, need: {gpu: {}}}}\nb: {pod: {description: d, from: a, need: null}}\nrun: {pod: {description: d, from: b, need: {gpu: {nvidia: null}}}}\n"},
		{name: "the candies of a host", of: "run", by: "run",
			doc:  "a: {description: d, need: {env: {DB: {}}, device: {kvm: {}}}}\nrun: {local: {description: d, connect: {shell: {}}, require: [a], b: {description: d, provide: {env: {DB: {value: x}}}}}}\n",
			bind: bound, need: `{"device":{"kvm":{"exclusive":false}}}`},
		{name: "the candies of a host that an instance takes", of: "run.in", by: "run.in",
			doc:  "a: {description: d, need: {env: {DB: {}}}}\nhost: {pod: {description: d, from: plain, in: {local: {description: d, require: [a], b: {description: d, provide: {env: {DB: {value: x}}}}}}}}\nrun: {pod: {description: d, from: host}}\n",
			bind: bound},
		{name: "an instance has other candies on its host", of: "run.in",
			doc:  "a: {description: d, need: {env: {DB: {}}}}\nb: {description: d, need: {device: {kvm: {}}}}\nhost: {pod: {description: d, from: plain, in: {local: {description: d, require: [a]}}}}\nrun: {pod: {description: d, from: host, in: {local: {require: [b]}}}}\n",
			need: `{"device":{"kvm":{"exclusive":false}}}`},
		{name: "a harness named by an alias", of: "run", doc: "codex: {harness: {}}\na: {description: &h codex}\nrun: {pod: {description: d, from: plain, need: {harness: {*h : {}}}}}\n",
			bind: `{"need":{"type":"harness","name":"codex","config":{}},"provide":{"node":"codex","config":{}},"deployment":"run"}`},
		{name: "a node beside an instance of an imported one", of: "one", by: "one.side",
			lib: "s: {source: {url: 'https://example.com/x'}}\nb: {description: d, from: s, provide: {env: {DB: {value: x}}}}\nc: {description: d, from: s, need: {env: {DB: {}}}}\nrun: {pod: {description: d, from: c}, side: {pod: {description: d, from: b}}}\n",
			doc: "one: {pod: {description: d, from: lib.run}}\n", bind: bound},
		{name: "a kind that has no subsystem in the table", of: "run", doc: "run: {cluster: {description: d, need: {device: {kvm: {}}}}}\n", need: `{"device":{"kvm":{"exclusive":false}}}`},
		{name: "a use of any GPU over a need of one", granted: "gpu  of run", of: "run", doc: "a: {description: d, from: src, need: {gpu: {}}}\nrun: {pod: {description: d, from: a, use: {gpu: {}}}}\n", use: `{"gpu":{}}`},
		{name: "a need of any GPU over a use of one", of: "run", doc: "a: {description: d, from: src, use: {gpu: {}}}\nrun: {pod: {description: d, from: a, need: {gpu: {}}}}\n", need: `{"gpu":{}}`},
		{name: "a later candy's use of any GPU over an earlier candy's need", granted: "gpu amd of run", of: "run",
			doc: "a: {description: d, from: src, need: {gpu: {}}}\nb: {description: d, from: a, use: {gpu: {}}}\nrun: {pod: {description: d, from: b, use: {gpu: {amd: {}}}}}\n", use: `{"gpu":{"amd":{"exclusive":false}}}`},
		{name: "a default taken back by a later candy", of: "run",
			doc: "a: {description: d, from: src, default: {need: {device: {kvm: {}}}}}\nb: {description: d, from: a, default: null}\nrun: {pod: {description: d, from: b}}\ndefault: {need: {device: {tun: {}}}}\n"},
		{name: "a volume from a box that needs", of: "data", doc: "web: {description: d, from: src, need: {env: {DB: {}}, device: {kvm: {}}}}\ndata: {volume: {description: d, from: web}}\n"},
		{name: "the default of a candy that an instance takes", of: "run.in", need: `{"device":{"kvm":{"exclusive":false}}}`,
			doc: "host: {pod: {description: d, from: plain, in: {local: {description: d, b: {description: d, default: {need: {device: {kvm: {}}}}}}}}}\nrun: {pod: {description: d, from: host}}\n"},
		{name: "the default of such a candy, which the instance writes too", of: "run.in", need: `{"device":{"kvm":{"exclusive":false}}}`,
			doc: "host: {pod: {description: d, from: plain, in: {local: {description: d, b: {description: d, default: {need: {device: {kvm: {}}}}}}}}}\nrun: {pod: {description: d, from: host, in: {local: {b: {description: e}}}}}\n"},
		{name: "the default of such a candy, and one more", of: "run.in", need: `{"device":{"kvm":{"exclusive":false},"tun":{"exclusive":false}}}`,
			doc: "host: {pod: {description: d, from: plain, in: {local: {description: d, b: {description: d, default: {need: {device: {kvm: {}}}}}}}}}\nrun: {pod: {description: d, from: host, in: {local: {b: {default: {need: {device: {tun: {}}}}}}}}}\n"},
		{name: "any GPU by a default, and one of a vendor", granted: "gpu amd of run", of: "run", doc: "a: {description: d, from: src, default: {use: {gpu: {}}}}\nrun: {pod: {description: d, from: a, use: {gpu: {amd: {}}}}}\n", use: `{"gpu":{"amd":{"exclusive":false}}}`},
		{name: "one of a vendor by a default, and any GPU", granted: "gpu amd of run", of: "run", doc: "a: {description: d, from: src, default: {use: {gpu: {amd: {}}}}}\nrun: {pod: {description: d, from: a, use: {gpu: {}}}}\n", use: `{"gpu":{"amd":{"exclusive":false}}}`},
		{name: "shared, and what a null takes back", of: "run", doc: "a: {description: d, from: src, need: {device: {kvm: {}}}}\ndefault: {need: {device: {kvm: {exclusive: true}}}}\nrun: {pod: {description: d, from: a, need: {device: {kvm: {exclusive: null}}}}}\n", need: `{"device":{"kvm":{}}}`},
		{name: "any GPU, and a device", granted: "device kvm of run, gpu  of run", of: "run", doc: "run: {pod: {description: d, from: plain, use: {gpu: {}, device: {kvm: {}}}}}\n", use: `{"device":{"kvm":{"exclusive":false}},"gpu":{}}`},
		{name: "the default of such a candy, taken back", of: "run.in",
			doc: "host: {pod: {description: d, from: plain, in: {local: {description: d, b: {description: d, default: {need: {device: {kvm: {}}}}}}}}}\nrun: {pod: {description: d, from: host, in: {local: {b: {default: null}}}}}\n"},
		{name: "the default of such a candy taken back keeps what it writes", of: "run.in",
			doc:  "host: {pod: {description: d, from: plain, in: {local: {description: d, b: {description: d, need: {device: {kvm: {}}}}}}}}\nrun: {pod: {description: d, from: host, in: {local: {b: {default: null}}}}}\n",
			need: `{"device":{"kvm":{"exclusive":false}}}`},
		{name: "any GPU, one of a vendor, and one of them needed", granted: "gpu amd of web", of: "run", doc: "a: {description: d, use: {gpu: {}}}\nweb: {description: d, from: src, require: [a], use: {gpu: {amd: {}}}}\nrun: {pod: {description: d, from: web, need: {gpu: {nvidia: {}}}}}\n",
			need: `{"gpu":{"nvidia":{"exclusive":false}}}`, use: `{"gpu":{"amd":{"exclusive":false}}}`},
		{name: "a harness of one's own and of one's default", of: "lib.run", lib: "codex: {harness: {}}\ns: {source: {url: 'https://example.com/x'}}\na: {pod: {description: d, from: s, need: {harness: {codex: {}}}}}\nrun: {pod: {description: d, from: a, need: {harness: {codex: {}}}}}\n",
			bind: `{"need":{"type":"harness","name":"lib.codex","config":{}},"provide":{"node":"lib.codex","config":{}},"deployment":"lib.run"}`},
		{name: "a device of which two steps say something", of: "run", doc: "a: {pod: {description: d, from: plain, need: {gpu: {amd: {memory: 8G}}}}}\nrun: {pod: {description: d, from: a, need: {gpu: {amd: {exclusive: true}}}}}\n",
			need: `{"gpu":{"amd":{"exclusive":true,"memory":"8G"}}}`},
		{name: "an entry default, and an entry beside it", of: "run", doc: "run: {pod: {description: d, from: plain, use: {env: {default: {default: y}, A: {default: z}, B: {}}}}}\n",
			bind: `{"need":{"type":"env","name":"A","config":{"default":"z"}},"deployment":"run"}` + "\n" + `{"need":{"type":"env","name":"B","config":{"default":"y"}},"deployment":"run"}`},
		{name: "an entry with a field of its own beside another", of: "run", doc: "run: {pod: {description: d, from: plain, use: {env: {default: {}, A: {default: z}, B: {}}}}}\n",
			bind: `{"need":{"type":"env","name":"A","config":{"default":"z"}},"deployment":"run"}`, without: "env B of run"},
		{name: "an entry default behind a null", of: "run", doc: "a: {pod: {description: d, from: plain, use: {env: {default: {default: y}}}}}\nb: {pod: {description: d, from: a, use: {env: {default: null}}}}\nrun: {pod: {description: d, from: b, use: {env: {DB: {}}}}}\n",
			without: "env DB of run"},
		{name: "a need behind a null", of: "run", doc: "a: {pod: {description: d, from: plain, need: {device: {kvm: {}}}}}\nb: {pod: {description: d, from: a, need: null}}\nrun: {pod: {description: d, from: b, need: {device: {tun: {}}}}}\n",
			need: `{"device":{"tun":{"exclusive":false}}}`},
		{name: "a type behind a null", of: "run", doc: "a: {pod: {description: d, from: plain, need: {device: {kvm: {}}}}}\nb: {pod: {description: d, from: a, need: {device: null}}}\nrun: {pod: {description: d, from: b, need: {device: {tun: {}}}}}\n",
			need: `{"device":{"tun":{"exclusive":false}}}`},
		{name: "a type of an alias", of: "run", doc: "a: {pod: {description: d, from: plain, need: {device: &d {kvm: {}}}, use: {device: *d}}}\nrun: {pod: {description: d, from: a, use: {device: {tun: {}}}}}\n",
			need: `{"device":{"kvm":{"exclusive":false}}}`, use: `{"device":{"tun":{"exclusive":false}}}`, granted: "device tun of run"},
		{name: "two amounts, the deployment's holds", of: "run", doc: "web: {description: d, from: src, need: {memory: {ram: {size: 2G}}}}\nrun: {pod: {description: d, from: web, need: {memory: {ram: {size: 1G}}}}}\n",
			need: `{"memory":{"ram":{"exclusive":false,"size":"1G"}}}`},
		{name: "a need of the deployment over a use with a default", of: "run", doc: "web: {description: d, from: src, use: {env: {DB: {default: y}}}}\ndb: {description: d, from: src, provide: {env: {DB: {value: x}}}}\nrun: {pod: {description: d, from: web, need: {env: {DB: {}}}}, side: {pod: {description: d, from: db}}}\n",
			bind: `{"need":{"type":"env","name":"DB","config":{}},"provide":{"node":"run.side","config":{"value":"x"}},"deployment":"run"}`},
		{name: "a use of the deployment over a need of the box", of: "run", doc: "web: {description: d, from: src, need: {env: {DB: {}}}}\nrun: {pod: {description: d, from: web, use: {env: {DB: {default: y}}}}}\n",
			bind: `{"need":{"type":"env","name":"DB","config":{"default":"y"}},"deployment":"run"}`},
		{name: "two provides of one stack, the later holds", of: "run", doc: "a: {description: d, provide: {env: {DB: {value: x}}}}\nweb: {description: d, from: src, require: [a], need: {env: {DB: {}}}, provide: {env: {DB: {value: y}}}}\nrun: {pod: {description: d, from: web}}\n",
			bind: `{"need":{"type":"env","name":"DB","config":{}},"provide":{"node":"run","config":{"value":"y"}},"deployment":"run"}`},
		{name: "a pod beside", of: "run", doc: "run: {pod: {description: d, from: plain}, side: {pod: {description: d, from: plain}}}\n"},
		{name: "a cluster on a host", of: "run", doc: "run: {local: {description: d, connect: {shell: {}}, in: {kubernetes: {description: d}}}}\n"},
		{name: "a pod in a cluster, which its driver drives", of: "run", doc: "run: {kubernetes: {description: d, in: {pod: {description: d, from: plain}}}}\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, _ := loadOf(t, capabilitySource+c.doc, c.lib)
			eachIsValid(t, p.projectLink)
			var d stage.Deployment
			if err := p.capabilitiesOf(p.named[spec.Ref(c.of)], &d); err != nil {
				t.Fatal(err)
			}
			bind, left := make([]string, 0, len(d.Bind)), make([]string, 0, len(d.Without))
			for _, b := range d.Bind {
				if want := spec.Key("type:" + b.Input.Need.Type); b.Key != want {
					t.Errorf("the request goes to %s, want %s", b.Key, want)
				}
				bind = append(bind, jsonOf(t, b.Input))
				if b.Input.Need.Type == "harness" && !slices.ContainsFunc(p.named[b.Node].Refs, func(r nodeReference) bool { return p.refs[r.To] == b.Input.Provide.Node }) {
					t.Errorf("%s does not refer to %s, which it needs", b.Node, b.Input.Provide.Node)
				}
			}
			for _, w := range d.Without {
				left = append(left, fmt.Sprintf("%s %s of %s", w.Type, w.Name, w.Node))
			}
			granted := make([]string, 0, len(d.Granted))
			for _, w := range d.Granted {
				granted = append(granted, fmt.Sprintf("%s %s of %s", w.Type, w.Name, w.Node))
			}
			for _, got := range [][3]string{
				{"bind", strings.Join(bind, "\n"), strings.NewReplacer("%s", c.of, "%p", c.by).Replace(c.bind)},
				{"need", jsonOf(t, d.Need), orEmpty(c.need)}, {"use", jsonOf(t, d.Use), orEmpty(c.use)},
				{"without", strings.Join(left, "\n"), c.without}, {"granted", strings.Join(granted, ", "), c.granted},
			} {
				if got[1] != got[2] {
					t.Errorf("%s:\n%s\nwant\n%s", got[0], got[1], got[2])
				}
			}
		})
	}
}

// TestAnInnerNodeNeedsATypeWithoutAName: a `host` row can need any entry of a type (D-NEST-7, D-HW-9).
func TestAnInnerNodeNeedsATypeWithoutAName(t *testing.T) {
	p, _ := loadOf(t, capabilitySource+"run: {pod: {description: d, from: plain, in: {pod: {description: d, from: plain}}}}\n", "")
	kinds := p.named["run"].Placed["in"].Project.kinds.Kinds
	row, was := kinds["pod"], kinds["pod"]
	row.host = map[string]map[string]map[string]any{"gpu": {}}
	kinds["pod"] = row
	t.Cleanup(func() { kinds["pod"] = was }) // the table is shared between loads
	var d stage.Deployment
	if err := p.capabilitiesOf(p.named["run"], &d); err != nil {
		t.Fatal(err)
	}
	if got := jsonOf(t, d.Need); got != `{"gpu":{}}` {
		t.Errorf("need %s", got)
	}
}

// TestAnEntryNamedByAReferenceHasItsWriter: the load names the node an entry references by its name in the load, and
// the entry is still that of the candy that writes it (D-CAP-3, D-REF-6).
func TestAnEntryNamedByAReferenceHasItsWriter(t *testing.T) {
	p, _ := loadOf(t, capabilitySource+"codex: {harness: {}}\nweb: {description: d, from: src, need: {harness: {codex: {}}}}\nrun: {pod: {description: d, from: web}}\n", "")
	var d stage.Deployment
	if err := p.capabilitiesOf(p.named["run"], &d); err != nil {
		t.Fatal(err)
	}
	if len(d.Bind) != 1 || d.Bind[0].Node != "web" {
		t.Errorf("the bindings %+v, want the one that web writes", d.Bind)
	}
}

// TestAVolumeHasTheNeedsItWrites: a volume is a deployment, so what it writes itself is solved; what the box it starts
// from writes is that box's, and the volume has only its content (D-CAP-3, D-CAP-6, D-VOL-7).
func TestAVolumeHasTheNeedsItWrites(t *testing.T) {
	const box = "web: {description: d, from: src, need: {env: {DB: {}}}, default: {need: {device: {kvm: {}}}}}\n"
	for doc, want := range map[string]string{
		"data: {volume: {description: d, from: web}}\n":                 "{}",
		"data: {volume: {description: d, need: {device: {tun: {}}}}}\n": `{"device":{"tun":{"exclusive":false}}}`,
		"data: {volume: {description: d, need: {env: {TOKEN: {}}}}}\n":  "no node provides the env TOKEN",
	} {
		p, err := tryLoad(t, capabilitySource+box+doc)
		var d stage.Deployment
		if err == nil {
			err = p.capabilitiesOf(p.named["data"], &d)
		}
		if err != nil {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %v, want %s", doc, err, want)
			}
			continue
		}
		if got := jsonOf(t, d.Need); got != want {
			t.Errorf("%s: need %s, want %s", doc, got, want)
		}
	}
}

// TestADocumentsDefaultGivesAVolumeNoNeed (D-DEF-2): a document's `default:` holds fields of a `pod` or `vm`, and a
// volume is granted nothing.
func TestADocumentsDefaultGivesAVolumeNoNeed(t *testing.T) {
	p, err := tryLoad(t, capabilitySource+"default: {need: {device: {kvm: {}}}, use: {env: {DB: {}}}}\ndata: {volume: {description: d}}\n")
	if err != nil {
		t.Fatal(err)
	}
	var d stage.Deployment
	if err := p.capabilitiesOf(p.named["data"], &d); err != nil {
		t.Fatal(err)
	}
	if got := jsonOf(t, []any{d.Need, d.Use, d.Without, d.Bind}); got != `[{},{},null,null]` {
		t.Errorf("a volume has %s", got)
	}
}

// TestAUseThatNothingProvidesIsRecorded (D-CAP-3, D-API-2): of an api, a role word and a parameter too, which the
// registry or a build binds and no realization.
func TestAUseThatNothingProvidesIsRecorded(t *testing.T) {
	for _, c := range []struct{ use, without string }{
		{"api: {nobody: {}}", "api nobody"},
		{"verb: {nobody: {}}", "verb nobody"},
		{"parameter: {size: {one_of: [s, l]}}", "parameter size"},
		{"parameter: {size: {one_of: [s, l], default: s}}", ""},
		{"kind: {pod: {}}", ""},
	} {
		p, err := tryLoad(t, capabilitySource+"a: {description: d, from: src, use: {"+c.use+"}}\nrun: {pod: {description: d, from: a}}\n")
		if err != nil {
			t.Fatal(c.use, err)
		}
		var d stage.Deployment
		if err := p.capabilitiesOf(p.named["run"], &d); err != nil {
			t.Fatal(c.use, err)
		}
		without := make([]string, 0, len(d.Without))
		for _, w := range d.Without {
			without = append(without, string(w.Type)+" "+string(w.Name))
		}
		if got := strings.Join(without, ", "); got != c.without || len(d.Bind) > 0 {
			t.Errorf("%s: without %q, want %q; bound %d", c.use, got, c.without, len(d.Bind))
		}
	}
}

// TestAnEntryDefaultCoversWhatTheDeploymentProvides (D-DEF-6): each endpoint of the composed deployment once, whoever
// writes it, and none that is taken back.
func TestAnEntryDefaultCoversWhatTheDeploymentProvides(t *testing.T) {
	const q = "provide: {endpoint: {q: {port: 80, protocol: http}}}"
	const run = "run: {pod: {description: d, from: a, publish: {default: {port: auto}}}}\n"
	for name, c := range map[string]struct {
		doc  string
		want []string
	}{
		"its own":            {"a: {description: d, from: src}\nrun: {pod: {description: d, from: a, " + q + ", publish: {default: {port: auto}}}}\n", []string{"q"}},
		"a candy's default":  {"a: {description: d, from: src, default: {" + q + "}}\n" + run, []string{"q"}},
		"two candies of one": {"b: {description: d, " + q + "}\na: {description: d, from: src, require: [b], " + q + "}\n" + run, []string{"q"}},
		"one taken back":     {"b: {description: d, " + q + "}\na: {description: d, from: src, require: [b]}\nrun: {pod: {description: d, from: a, provide: {endpoint: {q: null}}, publish: {default: {port: auto}}}}\n", nil},
	} {
		p, err := tryLoad(t, capabilitySource+c.doc)
		if err != nil {
			t.Error(name, ": ", err)
			continue
		}
		body, err := p.named["run"].body()
		if err != nil {
			t.Error(name, ": ", err)
			continue
		}
		published, _ := body.Value["publish"].(map[string]any)
		if got := slices.Sorted(maps.Keys(published)); !slices.Equal(got, c.want) {
			t.Errorf("%s: publishes %v, want %v", name, got, c.want)
		}
	}
}

// tryLoad loads one document of a project.
func tryLoad(t *testing.T, root string) (*loadedProject, error) {
	t.Helper()
	dir := writeTree(t, map[string]string{"charly.yml": root})
	r, err := openProject(dir, dir+"/none.yml", schemaBuiltins(), repoSource{}, nil)
	if err != nil {
		return nil, err
	}
	asked := &askedKinds{validate: map[string]spec.ValidateInput{}, resolve: map[string]spec.NodeInput{}, say: map[string][]spec.Diagnostic{}}
	return r.load(dir+"/none.yml", asked.call)
}

// TestAnInnerNodesNeedNamesThatNode: an error about it leads to the node that adds it (D-NEST-7).
func TestAnInnerNodesNeedNamesThatNode(t *testing.T) {
	p, _ := loadOf(t, capabilitySource+"run: {pod: {description: d, from: plain, in: {pod: {description: d, from: plain}}}}\n", "")
	needs := p.named["run"].innerNeeds()
	if len(needs) != 3 {
		t.Errorf("%d needs, want 3: %v", len(needs), needs)
	}
	for c, e := range needs {
		if got := e[0].String(); !strings.HasPrefix(got, "run.in (") || !strings.HasSuffix(got, "charly.yml:4) in run") {
			t.Errorf("the need %s %s is of %s", c.Type, c.Name, got)
		}
	}
}

// eachIsValid: only a node the schema takes has the defaults of the schema, so a test of others shows nothing.
func eachIsValid(t *testing.T, l *projectLink) {
	t.Helper()
	for _, n := range l.Order {
		if err := n.judge(); err != nil {
			t.Error(err)
		}
	}
}

// TestANeedOfAnyNamesItsNode: `gpu: {}` in a box is found like any other need (D-HW-2, D-HW-9).
func TestANeedOfAnyNamesItsNode(t *testing.T) {
	p, _ := loadOf(t, capabilitySource+"a: {description: d, from: src, need: {gpu: {}}}\nrun: {pod: {description: d, from: a}}\n", "")
	wanted, err := p.wanted(p.named["run"])
	if err != nil || len(wanted) != 1 {
		t.Fatalf("%d needs, want 1: %v", len(wanted), err)
	}
	if got := wanted[0].Entry.String(); !strings.HasPrefix(got, "a (") || !strings.HasSuffix(got, "charly.yml:4) in run") {
		t.Errorf("the need is of %s", got)
	}
}

func orEmpty(s string) string {
	if s == "" {
		return "{}"
	}
	return s
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestTheLoadRefusesACapabilityNoOneProvideBinds: an unbound need, and provides of two deployments, are errors that
// name the nodes (D-CAP-3).
func TestTheLoadRefusesACapabilityNoOneProvideBinds(t *testing.T) {
	const web = "web: {description: d, from: src, require: [a], need: {env: {DB: {}}}}\nrun: {pod: {description: d, from: web}}\n"
	for _, c := range []struct {
		name, doc string
		want      []string
	}{
		{"no provide", "a: {description: d}\n" + web, []string{"run: no node provides the env DB, which web (", " in run needs"}},
		{"only a node inside it provides it", "a: {description: d, need: {env: {DB: {}}}}\ndb: {description: d, from: src, provide: {env: {DB: {value: x}}}}\nweb: {description: d, from: src, require: [a]}\nrun: {pod: {description: d, from: web, in: {pod: {description: d, from: db}}}}\n",
			[]string{"run: no node provides the env DB, which a ("}},
		{"a need of what another uses", "a: {description: d, use: {env: {DB: {default: y}}}}\n" + web, []string{"run: no node provides the env DB, which web ("}},
		{"two deployments provide it", "db: {description: d, from: src, provide: {env: {DB: {value: x}}}}\nweb: {description: d, from: src, need: {env: {DB: {}}}}\nrun: {pod: {description: d, from: web}, one: {pod: {description: d, from: db}}, two: {pod: {description: d, from: db}}}\n",
			[]string{"run: two nodes it sees provide the env DB: db (", " in run.one, and db (", " in run.two (D-CAP-3)"}},
		{"two defaults of what another needs", "a: {description: d, use: {env: {DB: {default: y}}}}\nb: {description: d, use: {env: {DB: {default: z}}}}\nweb: {description: d, from: src, require: [a, b], need: {env: {DB: {}}}}\nrun: {pod: {description: d, from: web}}\n",
			[]string{"run: no node provides the env DB, which web ("}},
		{"a candy of a host", "a: {description: d, need: {env: {DB: {}}}}\nrun: {local: {description: d, connect: {shell: {}}, require: [a]}}\n",
			[]string{"run: no node provides the env DB, which a ("}},
	} {
		t.Run(c.name, func(t *testing.T) {
			l, err := stackedLink(t, capabilitySource+c.doc, nil)
			if err != nil {
				t.Fatal(err)
			}
			eachIsValid(t, l)
			said := fmt.Sprint(errors.Join(l.rules()...))
			for _, want := range c.want {
				if !strings.Contains(said, want) {
					t.Errorf("it says %q, want %q", said, want)
				}
			}
			if n, want := strings.Count(said, "D-CAP-3"), strings.Count(strings.Join(c.want, ""), "run: "); n != want {
				t.Errorf("%d errors, want %d: %s", n, want, said)
			}
		})
	}
}

// TestAnErrorNamesTheDocumentThatWritesTheNeed: a deployment takes needs from its source, from the `default:` of a
// candy and from that of a document, and its author looks for each where it stands.
func TestAnErrorNamesTheDocumentThatWritesTheNeed(t *testing.T) {
	const need = "need: {env: {DB: {}}}"
	const box = "s: {source: {url: 'https://example.com/x'}}\nb: {description: d, from: s}\n"
	for _, c := range []struct{ name, root, lib, local, want, of string }{
		{name: "its own", root: "run: {pod: {description: d, from: plain,\n " + need + "}}\n", want: "charly.yml:5"},
		{name: "its source", root: "run: {pod: {description: d, from: lib.run}}\n",
			lib: "s: {source: {url: 'https://example.com/x'}}\nb: {description: d, from: s}\nrun: {pod: {description: d, from: b,\n " + need + "}}\n", want: "lib/charly.yml:4"},
		{name: "a candy", root: "web: {description: d, from: src, require: [lib.a]}\nrun: {pod: {description: d, from: web}}\n",
			lib: "a: {description: d,\n default: {" + need + "}}\n", want: "lib/charly.yml:2"},
		{name: "the document", root: "run: {pod: {description: d, from: plain}}\ndefault: {" + need + "}\n", want: "charly.yml:5"},
		{name: "the document around an instance of an imported one", of: "run.in", root: "run: {pod: {description: d, from: lib.run}}\ndefault: {" + need + "}\n",
			lib: box + "run: {pod: {description: d, from: b, in: {pod: {description: d, from: b}}}}\n", want: "charly.yml:5"},
		{name: "a default around it", of: "run.in", root: "run: {cluster: {description: d, in: {pod: {description: d, from: plain}},\n default: {" + need + "}}}\n", want: "charly.yml:5"},
		{name: "the local document alone", root: "run: {pod: {description: d, from: plain}}\n", local: "\n\ndefault: {" + need + "}\n", want: "local.yml:3"},
		{name: "the local document", root: "run: {pod: {description: d, from: plain}}\ndefault: {need: {device: {kvm: {}}}}\n", local: "\n\ndefault: {" + need + "}\n", want: "local.yml:3"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := writeTree(t, map[string]string{"charly.yml": "import: {lib: {path: lib}}\n" + capabilitySource + c.root, "lib/charly.yml": c.lib + "z: {description: d}\nrepo: acme/lib\n", "local.yml": c.local})
			r, err := openProject(dir, filepath.Join(dir, "local.yml"), schemaBuiltins(), repoSource{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			p, err := r.load(filepath.Join(dir, "local.yml"), nil)
			if err != nil {
				t.Fatal(err)
			}
			if c.of == "" {
				c.of = "run"
			}
			if _, err := p.wanted(p.named[spec.Ref(c.of)]); err == nil || !strings.Contains(err.Error(), c.of+" ("+filepath.Join(dir, c.want)+") needs") && !strings.Contains(err.Error(), c.of+" ("+c.want+") needs") {
				t.Errorf("it says %v, want %s (%s)", err, c.of, c.want)
			}
		})
	}
}

// TestABindRequestSaysWhetherItIsNeeded (D-CAP-1): without a plugin that binds the type a need stops the realization, and
// a use goes without.
func TestABindRequestSaysWhetherItIsNeeded(t *testing.T) {
	p, _ := loadOf(t, capabilitySource+"run: {pod: {description: d, from: plain, provide: {env: {DB: {value: x}}}, need: {env: {DB: {}}}, use: {env: {MODE: {default: fast}}}}}\n", "")
	var d stage.Deployment
	if err := p.capabilitiesOf(p.named["run"], &d); err != nil {
		t.Fatal(err)
	}
	needed := map[spec.Text]bool{}
	for _, b := range d.Bind {
		needed[b.Input.Need.Name] = b.Needed
	}
	if len(needed) != 2 || !needed["DB"] || needed["MODE"] {
		t.Errorf("needed: %v", needed)
	}
}

// TestABindRequestNamesTheNodeThatWritesTheNeed (D-REF-6): a deployment has needs of its own, of a candy of an import, and
// of the deployment of an import it is made from.
func TestABindRequestNamesTheNodeThatWritesTheNeed(t *testing.T) {
	p, _ := loadOf(t, capabilitySource+"run: {pod: {description: d, from: lib.run, use: {env: {OWN: {default: x}}}}}\n",
		"src: {source: {url: 'https://example.com/x'}}\ntool: {description: d, use: {env: {TOOL: {default: x}}}}\nweb: {description: d, from: src, require: [tool]}\nrun: {pod: {description: d, from: web, use: {env: {TAKEN: {default: x}}}}}\n")
	var d stage.Deployment
	if err := p.capabilitiesOf(p.named["run"], &d); err != nil {
		t.Fatal(err)
	}
	by := map[spec.Text]spec.Ref{}
	for _, b := range d.Bind {
		by[b.Input.Need.Name] = b.By
	}
	if want := map[spec.Text]spec.Ref{"OWN": "run", "TAKEN": "lib.run", "TOOL": "lib.tool"}; !maps.Equal(by, want) {
		t.Errorf("the needs are by %v, want %v", by, want)
	}
}

// TestAFaultIsSaidOfTheDocumentThatWritesIt: a deployment gets what it needs, provides and publishes from many places, and
// each error leads to the one that wrote it. A document without a want has no fault.
func TestAFaultIsSaidOfTheDocumentThatWritesIt(t *testing.T) {
	const box = "s: {source: {url: 'https://example.com/x'}}\nb: {description: d, from: s}\n"
	const harness = "codex: {harness: {}}\nrun: {pod: {description: d, from: plain}}\n"
	for _, c := range []struct{ name, of, root, lib, local, want string }{
		{name: "a harness of a document's default", root: harness + "default: {need: {harness: {codex: {}}}}\n"},
		{name: "a harness of the local document's default, which the project needs too", root: "codex: {harness: {}}\nrun: {pod: {description: d, from: plain, need: {harness: {codex: {}}}}}\n", local: "default: {need: {harness: {codex: {}}}}\n", want: `run (local.yml:1) names the harness "codex"`},
		{name: "one that is not there", root: harness + "default: {need: {harness: {codx: {}}}}\n", want: `charly.yml:6: default: "codx" `},
		{name: "one that is no harness", root: harness + "default: {need: {harness: {plain: {}}}}\n", want: `charly.yml:6: default: "plain" is of the kind box`},
		{name: "a harness of the local document's default", root: harness, local: "default: {need: {harness: {codex: {}}}}\n", want: `run (local.yml:1) names the harness "codex"`},
		{name: "a candy inside a taken node", of: "run.in", lib: box + "run: {pod: {description: d, from: b, in: {local: {description: d, c: {description: d,\n default: {need: {env: {DB: {}}}}}}}}}\n",
			root: "run: {pod: {description: d, from: lib.run, in: {local: {c: {description: e}}}}}\n", want: "run.in (lib/charly.yml:4) needs"},
		{name: "a candy of the source and its copy in the instance are two", of: "run.in", lib: box + "run: {pod: {description: d, from: b, in: {local: {description: d, c: {description: d, provide: {env: {DB: {value: x}}}}}}}}\n",
			root: "run: {pod: {description: d, from: lib.run, in: {local: {require: [lib.run.in.c], use: {env: {DB: {}}}}}}}\n"},
		{name: "one address, taken and written", lib: box + "run: {pod: {description: d, from: b,\n\n\n provide: {endpoint: {q: {port: 1, protocol: http}}}}}\n",
			root: "run: {pod: {description: d, from: lib.run, provide: {endpoint: {r: {port: 1, protocol: http}}}}}\n", want: "lib/charly.yml:6: run: endpoints r (charly.yml:4) and q"},
		{name: "a publication by the local document", root: "run: {pod: {description: d, from: plain}}\n", local: "\n\ndefault: {publish: {nope: {port: 3}}}\n", want: `local.yml:3: run: publishes "nope"`},
		{name: "one port at two, by the local document", root: "web: {description: d, from: src, provide: {endpoint: {a: {port: 1, protocol: http, path: /a}, b: {port: 1, protocol: http, path: /b}}}}\nrun: {pod: {description: d, from: web, publish: {a: {port: 8001}}}}\n",
			local: "\ndefault: {publish: {b: {port: 8002}}}\n", want: "local.yml:2: run: publishes a at 8001 and b at 8002"},
		{name: "an endpoint taken back, and all published", root: "web: {description: d, from: src, provide: {endpoint: {z: null, q: {port: 1}}}}\nrun: {pod: {description: d, from: web, publish: {default: {port: auto}}}}\n"},
		{name: "the defaults of a need and of a use", root: "a: {description: d, from: src, provide: {endpoint: {a: {port: 1, protocol: http}, b: {port: 2, protocol: mcp}}}}\nrun: {pod: {description: d, from: a, need: {endpoint: {default: {protocol: http}, a: {}}}, use: {endpoint: {default: {protocol: mcp}, b: {}}}}}\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := writeTree(t, map[string]string{"charly.yml": "import: {lib: {path: lib}}\n" + capabilitySource + c.root, "lib/charly.yml": c.lib + "z: {description: d}\nrepo: acme/lib\n", "local.yml": c.local})
			r, err := openProject(dir, filepath.Join(dir, "local.yml"), schemaBuiltins(), repoSource{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			p, err := r.load(filepath.Join(dir, "local.yml"), nil)
			if err == nil {
				if c.of == "" {
					c.of = "run"
				}
				_, wanted := p.wanted(p.named[spec.Ref(c.of)])
				err = errors.Join(append(p.rules(), wanted)...)
			}
			if said := strings.ReplaceAll(fmt.Sprint(err), dir+string(filepath.Separator), ""); c.want == "" && err != nil || !strings.Contains(said, c.want) {
				t.Errorf("it says %s, want %s", said, c.want)
			}
		})
	}
}

// TestWhatInnerNodesDeriveMerges (D-DEF-3): a later inner node holds over an earlier one, field by field, a `false` says
// nothing, and no entry is changed by it.
func TestWhatInnerNodesDeriveMerges(t *testing.T) {
	first, later := map[string]any{"exclusive": true, "default": "x"}, map[string]any{"exclusive": false, "default": "y"}
	got, err := configOf("device", []capabilityEntry{{Derived: first}, {Derived: later}})
	if err != nil || got["exclusive"] != true || got["default"] != "y" {
		t.Errorf("merged %v, %v", got, err)
	}
	if first["default"] != "x" || len(later) != 2 {
		t.Errorf("the entries are now %v and %v", first, later)
	}
}

// TestAnEntryOfItsOwnProjectIsNotLent: what a node's own project writes, its own schema judges with the rest of the body.
func TestAnEntryOfItsOwnProjectIsNotLent(t *testing.T) {
	l, err := stackedLink(t, capabilitySource+"web: {description: d, from: src, need: {env: {DB: {}}, device: {}}}\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range l.all {
		if _, lent := l.lentTo(n, n.Resolved); len(lent) != 0 {
			t.Errorf("%s lends %d entries of its own project", n.Identity, len(lent))
		}
	}
}

// TestABodyOfALentEntryIsADocument: it holds the entry and nothing else, at the line of its key.
func TestABodyOfALentEntryIsADocument(t *testing.T) {
	key := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "DB", Line: 7}
	body := lentEntry{path: []string{"need", "env", "DB"}, key: key, value: &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}}.body()
	written, err := yaml.Marshal(body)
	if err != nil || string(written) != "need:\n    env:\n        DB: {}\n" {
		t.Errorf("%q, %v", written, err)
	}
	if at := body.Content[0]; at.Line != 7 {
		t.Errorf("the field stands at line %d", at.Line)
	}
}

// TestAMergedStepKeepsItsLines: a map that is put together of two steps, or whose nodes get their names in the load,
// stands where it was written, and its keys stay text.
func TestAMergedStepKeepsItsLines(t *testing.T) {
	l, err := stackedLink(t, capabilitySource+"db: {description: d, from: src}\n", nil)
	if err != nil {
		t.Fatal(err)
	}
	step := func(doc string) *yaml.Node {
		var tree yaml.Node
		if err := yaml.Unmarshal([]byte(doc), &tree); err != nil {
			t.Fatal(err)
		}
		return tree.Content[0]
	}
	one := step("need:\n  env:\n    db: {}\n")
	names := field(field(one, "need"), "env")
	l.targets[names.Content[0]] = l.all[slices.IndexFunc(l.all, func(n *linkedNode) bool { return n.Identity == "db" })]
	loaded := field(field(l.loadNames(one), "need"), "env")
	if key := loaded.Content[0]; loaded.Line != 3 || key.Line != 3 || key.Kind != yaml.ScalarNode || key.Value != "db" {
		t.Errorf("the names at line %d: the key %d %q at line %d", loaded.Line, key.Kind, key.Value, key.Line)
	}
	merged := l.mergeEntries(l.all[0], []string{"need"}, field(one, "need"), field(step("need:\n  gpu: {}\n"), "need"), map[*yaml.Node]bool{})
	if merged.Line != 2 {
		t.Errorf("the merged map at line %d", merged.Line)
	}
}

// TestABodyThatCannotBeReadIsAnError: a scalar that is not what its tag says fails the completion of a body, and whoever
// asks for the needs of a stack gets that error.
func TestABodyThatCannotBeReadIsAnError(t *testing.T) {
	p, _ := loadOf(t, capabilitySource+"a: {description: d, from: src, need: {gpu: {}}}\nrun: {pod: {description: d, from: a}}\n", "")
	bad := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: "abc"}
	run := p.named["run"]
	own := run.own
	run.own = &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{{Kind: yaml.ScalarNode, Value: "x"}, bad}}
	if _, err := p.wanted(run); err == nil || !strings.Contains(err.Error(), "run: ") {
		t.Errorf("the needs of a deployment with such a body: %v", err)
	}
	run.own = own
	a := p.named["a"]
	a.lent = []lentEntry{{path: []string{"need", "gpu"}, value: bad, table: a.Project.kinds}}
	if _, err := a.completed(); err == nil {
		t.Error("an entry that another project wrote is completed without its value")
	}
}

// TestAReferenceOfTheLocalDocumentIsOneError (D-REF-2): a name of the local document that stands for a node is refused,
// and nothing else is said of it.
func TestAReferenceOfTheLocalDocumentIsOneError(t *testing.T) {
	src := wordSource(t, map[string]map[string]string{"github.com/opencharly/plugin-rope:v1": {
		"charly.yml":         "plugin-rope:\n  module: example.com/rope\n  provide: {type: {rope: {}}}\n",
		"cue.mod/module.cue": "module: \"example.com/rope@v0\"\nlanguage: version: \"v0.18.0\"\ndeps: \"github.com/opencharly/spec@v0\": v: \"v0.0.0\"\n",
		"schema/rope.cue":    "package schema\n\nimport \"github.com/opencharly/spec/schema\"\n\n#RopeType: {key: schema.#Ref, need: {}, use: {}, provide: {}, ref: [\"harness\"]}\n",
	}})
	dir := writeTree(t, map[string]string{
		"charly.yml": "plugin: {rope: '@github.com/opencharly/plugin-rope:v1'}\nsrc: {source: {url: 'https://example.com/x'}}\nweb: {description: d, from: src}\nrun: {pod: {description: d, from: web}}\n",
		"local.yml":  "plugin: {rope: '@github.com/opencharly/plugin-rope:v1'}\ndefault: {need: {rope: {desk: {}}}}\n",
	})
	r, err := openProject(dir, filepath.Join(dir, "local.yml"), schemaBuiltins(), src, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.load(filepath.Join(dir, "local.yml"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.wanted(p.named["run"]); err == nil || !strings.Contains(err.Error(), "can name no node of a project (D-REF-2)") || strings.Contains(err.Error(), "\n") {
		t.Errorf("it says %v", err)
	}
}
