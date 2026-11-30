package backends

import "github.com/esrrhs/divvy/pkg/agent"

// Adapter-level re-exports kept so drivers can share the virtual handoff
// policy without duplicating it.
var (
	BuildHandoff  = agent.BuildHandoff
	ComposePrompt = agent.ComposePrompt
	Summarize     = agent.Summarize
)
