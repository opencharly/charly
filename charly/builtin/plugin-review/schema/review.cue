package schema

import "github.com/opencharly/spec/schema"

// Review a pull request with one call of a model, and print the review with its verdict, PASS or BLOCK.
//
// A setting of the model that is not given is not sent, so the provider decides it.
#ReviewSubcommand: schema.#CommandRow & {deadline: "2h", argument: #ReviewArgument, place: ["pull_request"]}

#ReviewArgument: {
	// The pull request, as owner/repo#number.
	pull_request!: #Thread

	// The model that reviews.
	model!: schema.#Text
	// The address of the provider's OpenAI-compatible API.
	base_url!: schema.#Text
	// The file with the rulebook the model reviews by.
	prompt_file!: schema.#Text

	// A file the model reads whole before the pull request, such as a design. Repeatable.
	context_file?: [...schema.#Text]
	// An issue the pull request implements, as owner/repo#number, whose thread the model reads. Repeatable.
	issue?: [...#Thread]
	// The id of a comment the model does not read. Repeatable.
	exclude_comment?: [...int64]
	// The most bytes of comments the model reads per thread. The newest are kept whole; the older ones are left out and counted.
	thread_max_bytes?: uint32

	// How much the model thinks, in the provider's own word.
	reasoning_effort?: schema.#Text
	// The most tokens the model writes, its reasoning included. The context check keeps them free.
	max_tokens?: uint32 @go(,optional=nillable)
	// The most tokens of the answer, for a provider that takes this limit.
	max_completion_tokens?: uint32 @go(,optional=nillable)
	// The sampling temperature.
	temperature?: number @go(,type=*float64)
	// The probability mass of nucleus sampling.
	top_p?: number @go(,type=*float64)
	// The frequency penalty.
	frequency_penalty?: number @go(,type=*float64)
	// The presence penalty.
	presence_penalty?: number @go(,type=*float64)
	// The sampling seed.
	seed?: int64 @go(,optional=nillable)
	// A sequence that ends the answer. Repeatable.
	stop?: [...schema.#Text]
	// The value of the x-opencode-session header, which keeps a provider's cache between requests.
	session_id?: schema.#Text

	// The size of the model's context window. A pull request that does not fit in it is refused.
	context_tokens?: uint32
	// The tokens of the window to keep free beside the answer.
	context_margin?: uint32
	// How long the model may be silent.
	idle_timeout: *"3m" | schema.#Duration
	// How long the whole request may take.
	timeout?: schema.#Duration

	// Write the request, the model's reasoning and its answer to standard error.
	debug: *false | bool
}

// #Thread — a pull request or an issue.
#Thread: =~"^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+#[1-9][0-9]*$"

// _verdict — the words a review can end with.
_verdict: {PASS: {}, BLOCK: {}} @vocab(review)
_verdictWord: [for w, _ in _verdict {w}]

// #Review — a review with its verdict, as `review --format json` prints it.
#Review: {
	verdict!: or(_verdictWord)
	text!:    string // the review as the model wrote it, its verdict line included
}
