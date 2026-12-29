package schema

import "list"
import "github.com/opencharly/spec/schema"

// #Marketplace — a corpus of skills and agent definitions as the harnesses' installers see it.
#Marketplace: {
	description!: schema.#Text
	caption!:     schema.#Text // D-KIND-6: the words a harness shows for the marketplace
	imprint!:     schema.#Name // D-KIND-6: the name its corpus is distributed under to the harnesses' installers
	keeper!:      schema.#Text // D-KIND-6: who answers for the corpus
	codebase!:    schema.#Repo // D-KIND-6: the repository the corpus is published in, which the installers fetch (D-REF-3)
	homepage?:    schema.#Url  // D-KIND-6: the page a harness links for the marketplace
	license!:     schema.#Text // D-KIND-6: the license the corpus is published under
	family!:      {[schema.#Name]: #MarketplaceFamily}
	settings?:    #MarketplaceSettings
} @owner(marketplace)

#MarketplaceSettings: {enabled_family?: schema.#NameSet} @owner(marketplace) // the families a harness enables, by key

#MarketplaceFamily: {
	bundle!:      schema.#Name // D-KIND-6: the family as a harness installs it: the first segment of `/<bundle>:<moniker>`
	caption?:     schema.#Text // the words a harness shows for the family
	category:     *"development" | schema.#SkillCategoryWord
	mcp_server?:  {[schema.#Name]: schema.#McpServer} // D-LAW-1: the MCP servers the family ships to a harness, by the contract's one shape
	description?: schema.#Text
	keyword?:     schema.#TextSet
	profile?:     [...or(_profileWord)] & list.UniqueItems()
} @owner(marketplace)

_profile:     {developer: {}, user: {}, container: {}} @vocab(marketplace)
_profileWord: [for w, _ in _profile {w}]
