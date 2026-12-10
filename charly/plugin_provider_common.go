package main

import (
	"encoding/json"
	"fmt"

	"github.com/opencharly/spec/climodel"
	"github.com/opencharly/spec/phase"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// plugin_provider_common.go — the shared capability metadata + capability-lift loop the two
// Provider placements build on. Everything byte-identical between the out-of-process grpcProvider
// and the compiled-in inprocProvider lives here ONCE (R3); each placement keeps only its
// transport-specific extras (grpcProvider: conn + broker + lifecycle/preresolve wiring + the
// executorInvoker reverse channel; inprocProvider: the in-proc pb.ProviderServer invoke).

// capMeta is the shared capability metadata every Provider carries regardless of placement — the
// fields + carrier methods that are identical for grpcProvider and inprocProvider. Both EMBED it,
// so the carrier interfaces (spec.StepContractCarrier / spec.StructuralKindCarrier /
// spec.ValidatingKindCarrier / spec.PhaseCarrier / primaryCarrier, plus the package-local
// kindInputDefCarrier) are satisfied ONCE for both placements via method promotion. The carrier
// interfaces + StepContract live in sdk/spec (K4-C relocation, provider_carriers.go) — an
// interface with an unexported method can only be satisfied by a type in the SAME package as the
// interface, so capMeta's carrier methods below are EXPORTED to satisfy them from across the
// package boundary.
type capMeta struct {
	class            ProviderClass
	word             string
	inputDef         string                   // the CUE def a class:kind capability DECLARES for the entity body it serves (ProvidedCapability.input_def); "" for every non-kind class and for a kind declaring none
	contract         *spec.StepContract       // set ONLY for a class:step capability declaring a StepContract (F3); nil otherwise
	structural       bool                     // set ONLY for a class:kind capability that decodes a STRUCTURAL entity (F5)
	validates        bool                     // set ONLY for a class:kind capability serving a deep ops.OpValidate check (F7/C8)
	contents         bool                     // set ONLY for a class:kind capability serving ops.OpContent (owned content, M1)
	phase            string                   // the plugin lifecycle phase (F9; sdk.Phase*, normalized — "" → runtime)
	primary          string                   // set ONLY for a class:verb capability declaring a scalar-sugar primary input field
	traits           *spec.DeployTraits       // set ONLY for a SUBSTRATE class:kind capability declaring #DeployTraits (P9); nil otherwise
	cmdParent        string                   // set for a class:command capability NESTING under a parent command word (e.g. "box" for `charly box generate`), read from the DECLARED wire ProvidedCapability.command_parent; "" → a top-level command
	subcmds          []climodel.CLISubcommand // set ONLY for a class:command capability declaring a subcommand catalog (F-CLI-NEST); empty → the flat pass-through holder
	commandModel     *spec.CLIModel           // set ONLY for class:command; CUE-generated reflected leaf grammar
	commandModelJSON []byte                   // exact validated transport payload, preserved across relays
	interactive      bool                     // set ONLY for a class:command capability DECLARING it needs a real terminal (ProvidedCapability.interactive); false → the command dispatches over the broker-backed Invoke(OpRun) lane
}

func (m capMeta) Reserved() string     { return m.word }
func (m capMeta) Class() ProviderClass { return m.class }

// DeclaredKindInputDef implements kindInputDefCarrier — the CUE def a class:kind
// capability DECLARES for the entity body it serves. For a FLAT plugin kind that is the
// capability's own self-contained input def (`#<Word>Input`); for a host-value-gated kind it
// names the body's value def (`#<Word>Value`), the shape the host validates and folds. Both
// placements answer identically: the value comes from the DECLARED wire capability (set by
// buildCapMeta), never from plugin Go.
func (m capMeta) DeclaredKindInputDef() string { return m.inputDef }

// CommandParent returns the parent command word this command nests UNDER (e.g. "box" for
// `charly box generate`), or "" for a top-level command. Both provider twins EMBED capMeta, so
// both satisfy NestedCommandProvider via promotion; the VALUE comes from the DECLARED wire
// ProvidedCapability.command_parent (set by buildCapMeta on every placement, compiled-in and
// out-of-process alike), never from a plugin-code interface — a nested command and its
// top-level same-word twin are distinct identities in either placement.
func (m capMeta) CommandParent() string { return m.cmdParent }

// InteractiveCommand reports whether a class:command capability DECLARED that it needs a real
// terminal — the ONE data-driven input to the command dispatch-lane decision (dispatchCommand).
// Both provider twins embed capMeta, so the answer is identical in either placement and comes
// from the DECLARED wire ProvidedCapability, never from plugin code.
func (m capMeta) InteractiveCommand() bool { return m.interactive }

// CommandModel returns a defensive copy of the plugin-published generated
// #CLIModel. It lets the host merge plugin-owned leaves into __cli-model.
func (m capMeta) CommandModel() *spec.CLIModel {
	if m.commandModel == nil {
		return nil
	}
	copy := *m.commandModel
	copy.Leaves = append([]spec.CLILeaf(nil), m.commandModel.Leaves...)
	return &copy
}

func (m capMeta) commandModelPayload() []byte {
	return append([]byte(nil), m.commandModelJSON...)
}

// DeclaredStepContract implements spec.StepContractCarrier — a class:step capability's
// plugin-declared Scope/Venue/Gate/Emits (F3), nil/false for every other capability.
func (m capMeta) DeclaredStepContract() (spec.StepContract, bool) {
	if m.contract == nil {
		return spec.StepContract{}, false
	}
	return *m.contract, true
}

// IsStructuralKind implements spec.StructuralKindCarrier — a class:kind capability whose decode
// returns a spec.Deploy member tree (-> uf.Deploy) rather than a flat body (F5).
func (m capMeta) IsStructuralKind() bool { return m.structural }

// IsValidatingKind implements spec.ValidatingKindCarrier — a class:kind capability serving a deep
// ops.OpValidate check the host dispatches at load (F7/C8).
func (m capMeta) IsValidatingKind() bool { return m.validates }

// IsContentKind implements spec.ContentKindCarrier — a class:kind capability serving ops.OpContent,
// whose word the host publishes in the envelope's content_kinds.
func (m capMeta) IsContentKind() bool { return m.contents }

// IsCandyKind implements spec.CandyKindCarrier (F3.1) — the class:kind capability whose word is
// the candy box⊻layer factory kind. The kind-blind dispatch asks THIS (prov.(spec.CandyKindCarrier))
// instead of comparing pn.Disc to the "candy" literal — the kernel never names the word; the
// provider's own declared word answers. The compiled-in candy/plugin-candy-kind (class:kind,
// word:candy) is the only capability that returns true.
func (m capMeta) IsCandyKind() bool { return m.class == ClassKind && m.word == "candy" }

// PluginPhase implements spec.PhaseCarrier — the plugin lifecycle phase the kernel loads/invokes
// this capability in (F9; normalized, never empty).
func (m capMeta) PluginPhase() string { return m.phase }

// primaryInput implements primaryCarrier — a class:verb capability's declared scalar-sugar primary
// input field (empty for every other capability).
func (m capMeta) primaryInput() string { return m.primary }

// DeclaredDeployTraits implements spec.DeployTraitsCarrier — a SUBSTRATE class:kind capability's
// declared #DeployTraits (P9), nil for every other capability. deployTraitsFor reads it off the
// registry so kit.StampDescent can stamp node.Descent BY TRAIT, never by kind-word switch.
func (m capMeta) DeclaredDeployTraits() *spec.DeployTraits { return m.traits }

// declaredSubcommands implements commandSubcommandCarrier (provider_command_external.go) — a
// class:command capability's DECLARED one-level-deep CLI subcommand catalog (F-CLI-NEST), empty
// for every capability that doesn't declare one (preserving today's flat pass-through holder).
func (m capMeta) declaredSubcommands() []climodel.CLISubcommand { return m.subcmds }

// buildCapMeta lifts one advertised pb.ProvidedCapability into the shared capMeta both provider
// twins embed — the class/word plus the class-gated contract/structural/validates/phase/primary
// flags, applied IDENTICALLY regardless of placement (R3). The caller (liftCapabilities) has
// already validated the class + word are well-formed.
func buildCapMeta(c *pb.ProvidedCapability) (capMeta, error) {
	m := capMeta{class: ProviderClass(c.GetClass()), word: c.GetWord()}
	if m.class == ClassKind {
		// The DECLARED body def: a flat plugin kind names its self-contained input def, and a
		// host-value-gated kind names its value def. kindValueDefPath reads it to follow the
		// provider's declared shape instead of a host-side kind list.
		m.inputDef = c.GetInputDef()
	}
	if raw := c.GetCommandModelJson(); len(raw) > 0 {
		if m.class != ClassCommand {
			return capMeta{}, fmt.Errorf("capability %s:%s carries command_model_json outside class=command", m.class, m.word)
		}
		var model spec.CLIModel
		if err := json.Unmarshal(raw, &model); err != nil {
			return capMeta{}, fmt.Errorf("command %s model: %w", m.word, err)
		}
		if err := climodel.ValidateGenerated("#CLIModel", model); err != nil {
			return capMeta{}, fmt.Errorf("command %s model: %w", m.word, err)
		}
		m.commandModel = &model
		m.commandModelJSON = append([]byte(nil), raw...)
	}
	// A class:step capability may DECLARE its install-step contract (F3): hostBuildConstructStep
	// builds an externalStep carrying the plugin-declared Scope/Venue/Gate/Emits, and reads
	// PluginPaths to decide whether the step's INPUT receives the connected plugin set.
	//
	// EVERY field of the declared contract must be transcribed here: a field the plugin declares
	// and this conversion drops is a capability the host cannot act on, silently. Measured
	// (opencharly/charly#1131): PluginPaths was added to the wire and to the two conversions in
	// `spec`/`sdk`, and THIS one was missed, so a plugin declared the flag, the host saw `false`,
	// and the step refused with "the deploying charly supplied no connected plugin set" — the
	// failure was loud only because the step's own contract refuses rather than guesses.
	if sc := c.GetStepContract(); m.class == ClassStep && sc != nil {
		m.contract = &spec.StepContract{
			Scope:       spec.ScopeFromName(sc.GetScope()),
			Venue:       spec.Venue(sc.GetVenue()),
			Gate:        spec.Gate(sc.GetGate()),
			Emits:       sc.GetEmits(),
			PluginPaths: sc.GetPluginPaths(),
		}
	}
	// A class:kind capability may declare it decodes a STRUCTURAL entity (F5): runPluginKind folds
	// its spec.Deploy reply into uf.Deploy instead of landing a flat body opaquely.
	if m.class == ClassKind && c.GetStructural() {
		m.structural = true
	}
	// A class:kind capability may declare a deep ops.OpValidate check (F7/C8).
	if m.class == ClassKind && c.GetValidates() {
		m.validates = true
	}
	// A class:kind capability may declare it serves ops.OpContent (owned content, M1).
	if m.class == ClassKind && c.GetContents() {
		m.contents = true
	}
	// Every capability declares a lifecycle PHASE (F9; normalized, default runtime).
	m.phase = phase.NormalizePhase(c.GetPhase())
	if m.class == ClassVerb {
		m.primary = c.GetPrimary()
	}
	// A class:command capability may DECLARE a one-level-deep subcommand catalog (F-CLI-NEST):
	// collectExternalCommandPlugins builds a REAL nested Kong holder from it instead of the flat
	// pass-through, and buildCLIModel synthesizes a "<word>.<name>" leaf per entry for MCP.
	if m.class == ClassCommand {
		// The command's PARENT — part of its identity — travels on the wire
		// (ProvidedCapability.command_parent), DECLARED by the plugin exactly like every other
		// capability fact, so a nested command keys at command:<word>:<parent> identically in
		// both placements (no plugin-code sniffing, no out-of-process gap). A parent on a
		// non-command capability is off-grammar (only commands nest) and rejected here.
		if p := c.GetCommandParent(); p != "" {
			m.cmdParent = p
		}
		// A command may DECLARE that it needs a real terminal (ProvidedCapability.interactive):
		// `shell`, `logs -f`, `mcp serve --stdio`. The DECLARATION is what selects the dispatch
		// lane — a declaring command keeps the process-replacing exec lane (its child becomes the
		// process and inherits the terminal), and every non-declaring command dispatches over the
		// broker-backed Invoke(OpRun) lane with the host reverse channel attached, so it behaves
		// IDENTICALLY compiled-in and runtime-loaded. Data-driven by design: no class-wide
		// exemption, and no inference from plugin Go (opencharly/charly#1006).
		if c.GetInteractive() {
			m.interactive = true
		}
		for _, sc := range c.GetSubcommands() {
			m.subcmds = append(m.subcmds, climodel.CLISubcommand{Name: sc.GetName(), Help: sc.GetHelp(), Hidden: sc.GetHidden()})
		}
	} else if c.GetCommandParent() != "" {
		return capMeta{}, fmt.Errorf("capability %s:%s carries command_parent outside class=command", m.class, m.word)
	}
	// A SUBSTRATE class:kind capability may declare #DeployTraits (P9): kit.StampDescent stamps
	// them onto node.Descent so the deploy behaviour is consulted BY TRAIT, not by kind word.
	if m.class == ClassKind {
		if dt := c.GetDeployTraits(); dt != nil {
			var host *spec.Need
			if raw := dt.GetHostJson(); len(raw) > 0 {
				var row spec.Need
				if err := json.Unmarshal(raw, &row); err != nil {
					return capMeta{}, fmt.Errorf("capability %s:%s deploy traits host row: %w", m.class, m.word, err)
				}
				host = &row
			}
			m.traits = &spec.DeployTraits{
				Venue:                dt.GetVenue(),
				ImageBacked:          dt.GetImageBacked(),
				ImageContext:         dt.GetImageContext(),
				MachineVenue:         dt.GetMachineVenue(),
				ExclusiveVenue:       dt.GetExclusiveVenue(),
				LeafOnly:             dt.GetLeafOnly(),
				BracketedLifecycle:   dt.GetBracketedLifecycle(),
				BedTarget:            dt.GetBedTarget(),
				SupportsEphemeral:    dt.GetSupportsEphemeral(),
				SupportsFromSnapshot: dt.GetSupportsFromSnapshot(),
				Host:                 host,
			}
		}
	}
	return m, nil
}

// liftCapabilities is the ONE capability-lift loop both buildUnit (out-of-process) and
// buildUnitInProc (compiled-in) share (R3): it validates each advertised capability, builds its
// shared capMeta, hands that to the placement-specific newProvider factory (which adds the grpc
// conn + lifecycle/preresolve extras, or the in-proc pb.ProviderServer), and collects the
// per-capability input defs. `origin` labels the placement in the malformed-capability error.
func liftCapabilities(provided []*pb.ProvidedCapability, origin string, newProvider func(capMeta, *pb.ProvidedCapability) Provider) ([]Provider, map[string]string, error) {
	providers := make([]Provider, 0, len(provided))
	inputDefs := make(map[string]string, len(provided))
	for _, c := range provided {
		class := ProviderClass(c.GetClass())
		if !providerClasses[class] || c.GetWord() == "" {
			return nil, nil, fmt.Errorf("%s advertised malformed capability %q:%q", origin, c.GetClass(), c.GetWord())
		}
		meta, err := buildCapMeta(c)
		if err != nil {
			return nil, nil, fmt.Errorf("%s advertised invalid capability %s:%s: %w", origin, c.GetClass(), c.GetWord(), err)
		}
		providers = append(providers, newProvider(meta, c))
		if c.GetInputDef() != "" {
			inputDefs[provKey(class, c.GetWord())] = c.GetInputDef()
		}
	}
	return providers, inputDefs, nil
}
