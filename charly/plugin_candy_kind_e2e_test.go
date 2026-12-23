package main

const IMG_DOC = "my-image:\n" +
	"    description: an image candy\n" +
	"    from: fedora\n" +
	"    require:\n" +
	"        - redis\n"

const LAYER_DOC = "my-layer:\n" +
	"    description: a layer\n" +
	"    package:\n" +
	"        - git\n" +
	"    step:\n" +
	"        - run: install a marker\n" +
	"          command: \"true\"\n" +
	"          run_as: root\n" +
	"          guard: {creates: /tmp/marker}\n" +
	"        - check: the marker exists\n" +
	"          command: \"true\"\n"
