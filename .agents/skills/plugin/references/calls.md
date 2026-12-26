# Calls between a plugin and core

## Ask core

A plugin opens no file of charly's store, no secret and no other plugin by itself. It asks core for them, by a
request for one key and one method (D-ROLE-3, D-PROTO-13). An outside service, such as
a web address, it calls as any Go program does.

| It wants | It asks |
|---|---|
| to run a command where a deployment runs | `exec`, a `host` row |
| a record, content or a secret, to read or to keep | `get` and `put`, `host` rows |
| the resolved project, or its plugins | `project` and `closure`, `host` rows |
| something another plugin offers | that plugin's `api` key, which its own candy lists under `need:` or `use:` (D-CAP-5) |
| a method of a node, such as building it | the key of the node's kind, with the node and nothing core derives; a row that DESIGN permits only to a command is listed by its candy too, `need: {host: {build: {}}}` (D-ROLE-7). Core answers `status` and `venue` by the driver the host selects for the node; for a method it has no stage for, it answers `unavailable` |

In the SDK these are the methods of `sdk.Executor`, which `sdk.ExecutorForInvoke` returns from the context of
the call. Pass that context on: it says which call the request belongs to, and ends when the call ends. The methods
`Resolve`, `Validate`, `Venue` and `Migrate` send fields that only core derives, so core answers them `invalid` for a
node (D-ROLE-7).

A message is held to its definition on both ways: the header of the call, the request of a row, and for an `api` the
table in the module of the plugin that owns it. One that does not fit is answered `invalid` with the field, and nobody
serves it (D-PROTO-6). An empty text in `exec`, for `run_as` or an argument, does not fit.

A request DESIGN does not permit is answered `denied`. The permission is a line of the plugin's candy or a
change to DESIGN, never another way to the same thing.

## Answer with an error

**A verb and a command need little of this.** `sdk.CheckRow` answers a malformed input and an access core refused;
what `RunVerb` returns is only what it observed. An error of a command is printed for the person who typed it, so
the same care for its text applies. The rest is for every other role.

**When:** a method cannot do what it was asked. **Do:** return an `#Error` from it, and no reply (D-PROTO-7): one
code of the contract, a message that is safe to show and, when the call is about a node, that node in `Identity`.

| What happened | `code` |
|---|---|
| the request is malformed | `invalid` |
| the object it names does not exist | `not_found` |
| something the plugin needs cannot be reached, and your own code found that out | `unavailable` |
| core answered a request of yours, a call of `sdk.Executor`, with an error | the code core gave |
| anything else | `internal` |

The package `github.com/opencharly/spec/callerror` ends the call with the gRPC status of the code, and the status
carries the whole `#Error`. It is the same for a stream.

The request is in the bytes field that has the name of the method: for `resolve`, `ResolveInput.Resolve` holds a
`#NodeInput`. `schema/method_table.cue` of `spec` names the type of every method. Decode it with
`climodel.DecodeGeneratedJSON("#NodeInput", raw, &in)` of `spec`, which also refuses what the type does not allow
(`json.Unmarshal` alone lets `{}` pass). Its error names the definition and the field, as the message has to (D-PROTO-6),
and you may pass it on. It can quote the value it refused, which the caller sent; for a request that carries a secret, name the
definition and the field in a sentence of your own. `climodel` is `github.com/opencharly/spec/climodel`.

```go
// A malformed request: what it is about is not known yet.
return nil, callerror.Errorf("invalid", "%v", err)

// The call is about a node.
return nil, &callerror.Error{Said: spec.Error{Code: "unavailable", Message: "the storage service cannot be reached", Identity: in.Identity}}
```

- **Return an error core gave you through `callerror.Answer(err)`,** also when you wrapped it with `%w`: the caller
  reads core's code and `#Error`. It does not read the words you added, which only the status text shows.
  A failed connection to core needs no case of its own: who called you is behind the same connection.
- **Give every other failure a sentence of its own, with `internal`.** `callerror.Answer` would answer it with the
  text of the error, which may hold a path, an address or the text of another program.
- **Decide the code where the failure happens:** make an error value of your own there, and match it with
  `errors.Is`. A status another program sent is only its claim. Its `Unavailable` is `internal`, unless your own
  code knows the failure from something else: its own connection was refused (`errors.Is(err, syscall.ECONNREFUSED)`),
  or its own time limit ran out.
- **The message holds no path, no address and no text of another program.** Write the sentence yourself, and write the
  cause to the plugin's log, its standard error (D-PROTO-2).

**Done when:** a test calls the generated client against the generated server, once per row of the table that the
method can reach. It reads the `#Error` with `callerror.Received(err, nil)` and `errors.As` into a
`*callerror.Error`, and compares the code. For each `unavailable` and `internal`, it also puts a text into
the inner error and finds no part of it in the `#Error`. A direct Go call does not show what crosses the wire. A second server
of the test can stand in for core.
