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

// ToolCheck is the result of the check of one tool, or of one LLM connection (kind llm). It never carries a
// credential.
type ToolCheck struct {
	Name         string       `json:"name" validate:"required" desc:"gmalware, ges, open_search, scriptlab, the name of an MCP server of the client, or an LLM connection: llm_gateway, anthropic, claude_oauth, kitt"`
	Kind         string       `json:"kind" validate:"required,oneof=builtin mcp_server llm" desc:"builtin: a tool of the agent; mcp_server: an MCP server of the client; llm: an LLM connection"`
	Status       string       `json:"status" validate:"required,oneof=ok error not_configured skipped" desc:"not_configured: nothing set for this tool, nothing tested; skipped: only tested on request (it costs tokens)"`
	LatencyMS    int64        `json:"latency_ms,omitempty" desc:"duration of the check, in milliseconds"`
	Error        string       `json:"error,omitempty" desc:"why the check failed (unreachable, refused credentials, certificate...)"`
	Detail       string       `json:"detail,omitempty" desc:"what was checked, e.g. the endpoint and the account (never a secret)"`
	Tools        []string     `json:"tools,omitempty" desc:"tools found on the MCP server, or models offered by the LLM connection"`
	MissingTools []string     `json:"missing_tools,omitempty" desc:"tools (or models) named in the configuration but absent from the server"`
	Models       []ModelCheck `json:"models,omitempty" validate:"dive" desc:"llm: the steps that go through this connection"`
	Warnings     []string     `json:"warnings,omitempty" desc:"settings that do not fit (e.g. a field filled but not used by the LLM provider chosen)"`
}

// ModelCheck is one step of the agent (extraction, qualification, reverse) on an LLM connection: the model named in
// the configuration, the model actually sent, and the result of a short session when one was run.
type ModelCheck struct {
	Step       string `json:"step" validate:"required" desc:"extraction, qualification or reverse"`
	Configured string `json:"configured" desc:"model named in the configuration"`
	Sent       string `json:"sent" desc:"model sent to the connection"`
	Status     string `json:"status" validate:"required,oneof=ok error skipped" desc:"skipped: no session run (automatic check)"`
	LatencyMS  int64  `json:"latency_ms,omitempty"`
	Error      string `json:"error,omitempty"`
}
