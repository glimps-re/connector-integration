package events

// ToolsCheckEvent reports a check of the tools of an agent: each tool (MCP server or service) reached from the
// agent, with the credentials of its configuration. The agent sends it on request (task check-tools), at start
// and after each change of its configuration; the manager keeps the latest.
type ToolsCheckEvent struct {
	CheckID string      `json:"check_id" validate:"required" desc:"id given by the check-tools task, or chosen by the agent for an automatic check"`
	Trigger string      `json:"trigger" validate:"required,oneof=manual startup config" desc:"manual (button of the console), startup or config (after a change of the configuration)"`
	Status  string      `json:"status" validate:"required,oneof=running done" desc:"running: the check started; done: Tools holds every result"`
	Time    int64       `json:"time" desc:"unix timestamp, in seconds"`
	Tools   []ToolCheck `json:"tools,omitempty" validate:"dive"`
}

// ToolCheck is the result of the check of one tool. It never carries a credential.
type ToolCheck struct {
	Name         string   `json:"name" validate:"required" desc:"gmalware, ges, open_search, scriptlab, or the name of an MCP server of the client"`
	Kind         string   `json:"kind" validate:"required,oneof=builtin mcp_server" desc:"builtin: a tool of the agent; mcp_server: an MCP server of the client"`
	Status       string   `json:"status" validate:"required,oneof=ok error not_configured" desc:"not_configured: nothing set for this tool, nothing tested"`
	LatencyMS    int64    `json:"latency_ms,omitempty" desc:"duration of the check, in milliseconds"`
	Error        string   `json:"error,omitempty" desc:"why the check failed (unreachable, refused credentials, certificate...)"`
	Detail       string   `json:"detail,omitempty" desc:"what was checked, e.g. the endpoint and the account (never a secret)"`
	Tools        []string `json:"tools,omitempty" desc:"tools found on the MCP server"`
	MissingTools []string `json:"missing_tools,omitempty" desc:"tools listed in the configuration but absent from the server"`
}
