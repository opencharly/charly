// stage.cue — a pipeline's stage, as DESIGN.cue writes it (D-FLOW-1, D-FLOW-2, D-FLOW-3).
//
// The schema decides what one stage may be: exactly one arm, its fields, its words. What needs the
// whole pipeline — an `after:` that names no stage, a cycle, a `lane:` or a `when:` that names no
// parameter of it — is the kind's `validate` method (rules.go).
package schema

import "github.com/opencharly/spec/schema"

// What a run does when a stage fails.
_onError: {fail: {}, continue: {}, skip: {}}
_onErrorWord: [for w, _ in _onError {w}]

// An ask's outcome: the words a run settles on when its gate is answered (D-FLOW-3).
_answer: {granted: {}, refused: {}, cancelled: {}}
_answerWord: [for w, _ in _answer {w}]

#StageFields: {
	after?:      schema.#NameSet
	when?:       {[schema.#Name]: schema.#Matcher} // the stage runs when every named parameter matches
	timeout?:    schema.#Duration
	retry?:      schema.#Retry
	on_error:    *"fail" | or(_onErrorWord)
	lane?:       #Lane
	concurrency: *1 | schema.#Count // how many lanes, deployments or candies run at once
}

// #Lane — run once per item of the list a parameter holds.
#Lane: {over!: schema.#Name}

// #StageAlt — a stage does exactly one thing. In Go a #Stage is an open map, and the generated
// StageFields types the fields that every stage has (rules.go).
#StageAlt: {
	step:       {step!: [...schema.#DeploymentStep], #StageFields...} // a stage observes the host venue
	pipeline:   {pipeline!: schema.#Ref @ref(pipeline), #StageFields...}
	deployment: {deployment!: schema.#RefSet @ref(pod, vm, local, kubernetes), #StageFields...} // realize each, run its checks
	candy:      {candy!: schema.#RefSet @ref(candy, box), #StageFields...} // D-CHK-3: check each candy on its `on:` entries
	ask:        {ask!: #StageAsk, #StageFields...}
}
#Stage: or([for _, a in #StageAlt {a}])

// #StageAsk — an ask carries its answer channel, so a question with no channel is not an ask.
#StageAsk: {prompt!: schema.#Text, answer!: #Answer}
#Answer: {expect?: schema.#Matcher, unanswered: *"refused" | or(_answerWord)}
