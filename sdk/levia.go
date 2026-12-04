package sdk

// LeviaConfig is the console-managed configuration of the Levia agent (GLIMPS Malware
// false positive / false negative qualification). Prompts, detailed rules and LLM
// gateway routes stay in the agent repository (prim.yaml); only the settings an
// operator changes day to day live here.
//
// Levia does not embed CommonConnectorConfig: it does not submit files, and the
// GLIMPS Malware expert API refuses "lite" submission tokens, so it authenticates
// with a dedicated service account.
type LeviaConfig struct {
	GMalwareExpertURL   string `json:"gmalware_expert_url" yaml:"gmalware_expert_url" mapstructure:"gmalware_expert_url" validate:"required,url" desc:"GLIMPS Malware expert API URL (e.g. https://<instance>/api/expert)"`
	GMalwareUsername    string `json:"gmalware_username" yaml:"gmalware_username" mapstructure:"gmalware_username" validate:"required" desc:"GLIMPS Malware service account dedicated to Levia (submission tokens are refused by the expert API)"`
	GMalwarePassword    string `json:"gmalware_password,omitempty" yaml:"gmalware_password" mapstructure:"gmalware_password" password:"true" validate:"required" desc:"Password of the GLIMPS Malware service account"`
	GMalwareNoCertCheck bool   `json:"gmalware_no_cert_check" yaml:"gmalware_no_cert_check" mapstructure:"gmalware_no_cert_check" desc:"Disable certificate check for GLIMPS Malware"`

	LLMGatewayURL string `json:"llm_gateway_url" yaml:"llm_gateway_url" mapstructure:"llm_gateway_url" validate:"omitempty,url" desc:"LLM gateway URL (Anthropic format). Leave empty to call the Anthropic API directly"`
	LLMGatewayKey string `json:"llm_gateway_key,omitempty" yaml:"llm_gateway_key" mapstructure:"llm_gateway_key" password:"true" desc:"Virtual key of Levia on the LLM gateway"`
	// Without gateway (J0), Levia calls the Anthropic API directly with this key. It is stored encrypted by the
	// console like the other connector secrets and pushed to the agent with its config.
	AnthropicAPIKey string `json:"anthropic_api_key,omitempty" yaml:"anthropic_api_key" mapstructure:"anthropic_api_key" password:"true" desc:"Anthropic API key (Console key), used only when no LLM gateway URL is set"`
	// Development only: a Claude subscription token (claude setup-token) instead of an API key. It uses the
	// subscription of the person who created it and its usage limits; costs are estimates, not billed.
	ClaudeOAuthToken string `json:"claude_oauth_token,omitempty" yaml:"claude_oauth_token" mapstructure:"claude_oauth_token" password:"true" desc:"Development only: Claude subscription token from 'claude setup-token'. Takes precedence over AnthropicAPIKey; leave empty in production"`

	// kitt (GLIMPS LLM server, a LiteLLM gateway in front of the models of its provider): used for the steps whose
	// model is a kitt model, by its stable alias (kitt-sonnet, kitt-haiku, kitt-opus) or kitt/<model>. The other
	// steps keep the Anthropic API.
	KittURL         string `json:"kitt_url" yaml:"kitt_url" mapstructure:"kitt_url" validate:"omitempty,url" desc:"kitt URL (e.g. https://kitt.glimps.lan), used for the steps whose model is a kitt model (kitt-sonnet, kitt-haiku, kitt-opus, kitt/<model>). Ignored when an LLM gateway URL is set"`
	KittAPIKey      string `json:"kitt_api_key,omitempty" yaml:"kitt_api_key" mapstructure:"kitt_api_key" password:"true" desc:"kitt API key of this agent (given by the kitt team)"`
	KittAPI         string `json:"kitt_api" yaml:"kitt_api" mapstructure:"kitt_api" validate:"omitempty,oneof=anthropic openai" desc:"anthropic (default): the agent calls the Anthropic route of kitt (LiteLLM /v1/messages) directly; openai: Levia translates to /v1/chat/completions itself"`
	KittCACert      string `json:"kitt_ca_cert" yaml:"kitt_ca_cert" mapstructure:"kitt_ca_cert" desc:"PEM certificate of the authority that signed the kitt certificate, when it is not a public one (pasted on one line is fine)"`
	KittNoCertCheck bool   `json:"kitt_no_cert_check" yaml:"kitt_no_cert_check" mapstructure:"kitt_no_cert_check" desc:"Disable certificate check for kitt (prefer KittCACert)"`

	Trigger          string   `json:"trigger" yaml:"trigger" mapstructure:"trigger" validate:"required,oneof=manual autonomous both" desc:"Who launches a qualification: an analyst (manual), Levia itself (autonomous) or both"`
	SourceConnectors []string `json:"source_connectors" yaml:"source_connectors" mapstructure:"source_connectors" desc:"IDs of the connectors whose mitigations are qualified automatically (autonomous trigger)"`

	Actions          LeviaActionsConfig    `json:"actions" yaml:"actions" mapstructure:"actions" desc:"Who decides the actions proposed for each category"`
	Deepening        LeviaDeepeningConfig  `json:"deepening" yaml:"deepening" mapstructure:"deepening" desc:"Whether Levia runs its deepening proposals itself until it is confident enough to close the case"`
	Rules            LeviaRulesConfig      `json:"rules" yaml:"rules" mapstructure:"rules" desc:"Thresholds of the rule-based triage, applied before the agent"`
	GES              LeviaGESConfig        `json:"ges" yaml:"ges" mapstructure:"ges" desc:"Read access to GES (GLIMPS Email Security), to qualify the email mitigations of a GES connector"`
	CustomMCPServers []LeviaMCPServer      `json:"custom_mcp_servers" yaml:"custom_mcp_servers" mapstructure:"custom_mcp_servers" validate:"dive" desc:"MCP servers of the client (CMDB, EDR, SIEM, internal IOC base) Levia may query; a tool not listed is refused"`
	OpenSearch       LeviaOpenSearchConfig `json:"open_search" yaml:"open_search" mapstructure:"open_search" desc:"Open web search of hashes, IOCs and strings, with rights per kind of query"`
	FalseNegatives   LeviaFNSearchConfig   `json:"false_negatives" yaml:"false_negatives" mapstructure:"false_negatives" desc:"Search of false negative candidates among clean or low-score analyses"`
	Models           LeviaModelsConfig     `json:"models" yaml:"models" mapstructure:"models" desc:"Model used at each step: claude-opus, claude-sonnet, claude-haiku (Anthropic API) or a kitt model by its alias (kitt-sonnet, kitt-haiku, kitt-opus) or kitt/<model>"`
	Budgets          LeviaBudgetsConfig    `json:"budgets" yaml:"budgets" mapstructure:"budgets" desc:"Hard limits on cost, turns and duration"`

	Workers int  `json:"workers" yaml:"workers" mapstructure:"workers" validate:"min=1" reconfigurable:"false" desc:"Number of qualifications processed in parallel (restart required)"`
	Debug   bool `json:"debug" yaml:"debug" mapstructure:"debug" desc:"Enable debug log"`
}

type LeviaActionsConfig struct {
	FalsePositive string `json:"false_positive" yaml:"false_positive" mapstructure:"false_positive" validate:"required,oneof=validation autonomous" desc:"Restoring a false positive: wait for an analyst (validation) or let Levia act on high-confidence conclusions (autonomous)"`
	FalseNegative string `json:"false_negative" yaml:"false_negative" mapstructure:"false_negative" validate:"required,oneof=validation autonomous" desc:"Reporting a false negative: wait for an analyst (validation) or let Levia act on high-confidence conclusions (autonomous)"`
}

// LeviaDeepeningConfig lets Levia chain its own deepening proposals (resubmission, capa, targeted reverse)
// until its conclusion reaches the target confidence, within a number of rounds and a total cost.
type LeviaDeepeningConfig struct {
	Mode             string  `json:"mode" yaml:"mode" mapstructure:"mode" validate:"omitempty,oneof=validation until_confident" desc:"validation (default): each deepening waits for an analyst; until_confident: Levia runs its deepening proposals itself until its conclusion reaches the target confidence"`
	TargetConfidence string  `json:"target_confidence" yaml:"target_confidence" mapstructure:"target_confidence" validate:"omitempty,oneof=medium high" desc:"Confidence at which Levia stops deepening and closes the case (until_confident mode, default high)"`
	MaxRounds        int     `json:"max_rounds" yaml:"max_rounds" mapstructure:"max_rounds" validate:"min=0,max=10" desc:"Maximum number of automatic deepening sessions per qualification (0: default 3)"`
	MaxCostUSD       float64 `json:"max_cost_usd" yaml:"max_cost_usd" mapstructure:"max_cost_usd" validate:"gte=0" desc:"Maximum total LLM cost of one qualification, all sessions included, beyond which Levia stops deepening (USD, 0: default 5)"`
}

// LeviaGESConfig gives Levia read access to GES: the facts of the email it qualifies (headers, authentication,
// links, rules, attachment verdicts); the body only once an analyst approved it.
type LeviaGESConfig struct {
	URL         string `json:"url" yaml:"url" mapstructure:"url" validate:"omitempty,url" desc:"GES URL (e.g. https://ges.example.glimps.re); empty: emails are not qualified"`
	Username    string `json:"username" yaml:"username" mapstructure:"username" desc:"GES account of Levia (read access to the emails)"`
	Password    string `json:"password,omitempty" yaml:"password" mapstructure:"password" password:"true" desc:"Password of the GES account"`
	NoCertCheck bool   `json:"no_cert_check" yaml:"no_cert_check" mapstructure:"no_cert_check" desc:"Disable certificate check for GES"`
}

// LeviaMCPServer is an MCP server of the client, reached over the network (streamable HTTP or SSE: no stdio, nothing
// of the client runs in the Levia container).
// Its tools are refused unless listed: one cannot tell whether a tool of the client reads or acts.
type LeviaMCPServer struct {
	Name            string   `json:"name" yaml:"name" mapstructure:"name" validate:"required,max=32" desc:"Short name, lowercase letters, digits and dashes: prefix of its tools for Levia"`
	URL             string   `json:"url" yaml:"url" mapstructure:"url" validate:"required,url" desc:"Endpoint of the MCP server (e.g. https://host/mcp for streamable HTTP, https://host/sse for SSE)"`
	Transport       string   `json:"transport" yaml:"transport" mapstructure:"transport" validate:"omitempty,oneof=http sse" desc:"Transport of the MCP server: http (streamable HTTP, default) or sse (legacy HTTP+SSE)"`
	Description     string   `json:"description" yaml:"description" mapstructure:"description" validate:"max=1000" desc:"What the server knows (given to Levia so that it knows when to use it)"`
	AuthHeader      string   `json:"auth_header" yaml:"auth_header" mapstructure:"auth_header" desc:"Header carrying the credential (empty: Authorization)"`
	AuthValue       string   `json:"auth_value,omitempty" yaml:"auth_value" mapstructure:"auth_value" password:"true" desc:"Credential sent in the header (e.g. 'Bearer <token>')"`
	AutonomousTools []string `json:"autonomous_tools" yaml:"autonomous_tools" mapstructure:"autonomous_tools" desc:"Tools Levia may call on its own (read-only tools)"`
	ApprovalTools   []string `json:"approval_tools" yaml:"approval_tools" mapstructure:"approval_tools" desc:"Tools Levia may only call after an analyst approved the exact call"`
}

// LeviaOpenSearchConfig sets what Levia may search on the web. A query tells a third party what is looked for:
// a public hash says little, a string taken from a client file may say a lot (TLP:AMBER).
type LeviaOpenSearchConfig struct {
	Enabled        bool     `json:"enabled" yaml:"enabled" mapstructure:"enabled" desc:"Let Levia search the web through the mcp-opensearch service"`
	EngineURL      string   `json:"engine_url" yaml:"engine_url" mapstructure:"engine_url" validate:"omitempty,url" desc:"SearXNG instance queried by mcp-opensearch (empty: http://searxng:8080)"`
	Hash           string   `json:"hash" yaml:"hash" mapstructure:"hash" validate:"omitempty,oneof=off on_approval autonomous" desc:"Queries on a hash (sha256, sha1, md5): off, on_approval or autonomous (default autonomous)"`
	IOC            string   `json:"ioc" yaml:"ioc" mapstructure:"ioc" validate:"omitempty,oneof=off on_approval autonomous" desc:"Queries on a domain, IP, URL or malware family: off, on_approval or autonomous (default on_approval)"`
	Strings        string   `json:"strings" yaml:"strings" mapstructure:"strings" validate:"omitempty,oneof=off on_approval autonomous" desc:"Queries on a string, mutex, path or file name taken from the sample: off, on_approval or autonomous (default on_approval)"`
	MaxQueries     int      `json:"max_queries" yaml:"max_queries" mapstructure:"max_queries" validate:"min=0,max=50" desc:"Maximum queries per agent session (0: default 10)"`
	AllowedDomains []string `json:"allowed_domains" yaml:"allowed_domains" mapstructure:"allowed_domains" desc:"Only pages of these domains may be read (empty: any domain not denied)"`
	DeniedDomains  []string `json:"denied_domains" yaml:"denied_domains" mapstructure:"denied_domains" desc:"Pages of these domains are never read"`
}

type LeviaRulesConfig struct {
	TPIgnoreScoreMin int `json:"tp_ignore_score_min" yaml:"tp_ignore_score_min" mapstructure:"tp_ignore_score_min" validate:"min=0,max=10000" desc:"GLIMPS Malware score at or above which a malicious verdict with concordant strong sources is kept without the agent (TP ignored)"`
	TNIgnoreScoreMax int `json:"tn_ignore_score_max" yaml:"tn_ignore_score_max" mapstructure:"tn_ignore_score_max" validate:"min=0,max=10000" desc:"GLIMPS Malware score at or below which a clean verdict is kept without the agent (TN ignored)"`
}

type LeviaFNSearchConfig struct {
	Enabled  bool `json:"enabled" yaml:"enabled" mapstructure:"enabled" desc:"Periodically search GLIMPS Malware for false negative candidates"`
	ScoreMin int  `json:"score_min" yaml:"score_min" mapstructure:"score_min" validate:"min=-2000,max=10000" desc:"Lowest score of a candidate analysis"`
	ScoreMax int  `json:"score_max" yaml:"score_max" mapstructure:"score_max" validate:"min=-2000,max=10000,gtefield=ScoreMin" desc:"Highest score of a candidate analysis"`
	// Period bounds: 1h (3600000000000 ns) to 30 days (2592000000000000 ns)
	Period Duration `json:"period" yaml:"period" mapstructure:"period" validate:"min=3600000000000,max=2592000000000000" desc:"How far back to search, from 1h to 720h (e.g. '24h')"`
	// Frequency bounds: 1m (60000000000 ns) to 24h (86400000000000 ns)
	Frequency     Duration `json:"frequency" yaml:"frequency" mapstructure:"frequency" validate:"min=60000000000,max=86400000000000" desc:"Interval between two searches, from 1m to 24h (e.g. '1h'); applied from the next search"`
	Submitters    []string `json:"submitters" yaml:"submitters" mapstructure:"submitters" desc:"GLIMPS Malware submitters to watch (one submission token per managed connector); empty: every analysis the Levia account can see"`
	MaxCandidates int      `json:"max_candidates" yaml:"max_candidates" mapstructure:"max_candidates" validate:"min=1,max=200" desc:"Maximum number of candidates queued by one search"`
}

type LeviaModelsConfig struct {
	Extraction    string `json:"extraction" yaml:"extraction" mapstructure:"extraction" validate:"required" desc:"Model used to extract facts from the analysis (e.g. claude-haiku)"`
	Qualification string `json:"qualification" yaml:"qualification" mapstructure:"qualification" validate:"required" desc:"Model used to qualify the analysis (e.g. claude-sonnet, or a kitt model such as kitt-sonnet)"`
	Reverse       string `json:"reverse" yaml:"reverse" mapstructure:"reverse" validate:"required" desc:"Model used for reverse engineering and unresolved doubts (e.g. claude-opus)"`
}

type LeviaBudgetsConfig struct {
	MaxCostUSDPerAnalysis float64  `json:"max_cost_usd_per_analysis" yaml:"max_cost_usd_per_analysis" mapstructure:"max_cost_usd_per_analysis" validate:"gt=0" desc:"Maximum LLM cost of one qualification, in USD"`
	MaxCostUSDPerDay      float64  `json:"max_cost_usd_per_day" yaml:"max_cost_usd_per_day" mapstructure:"max_cost_usd_per_day" validate:"gt=0" desc:"Maximum LLM cost per day (qualifications, deepening and chat), in USD; beyond it qualifications stay queued and the chat does not answer"`
	MaxTurns              int      `json:"max_turns" yaml:"max_turns" mapstructure:"max_turns" validate:"min=1" desc:"Maximum number of agent turns per qualification"`
	Timeout               Duration `json:"timeout" yaml:"timeout" mapstructure:"timeout" desc:"Maximum duration of one qualification (e.g. '20m')"`
	AlertPercent          int      `json:"alert_percent" yaml:"alert_percent" mapstructure:"alert_percent" validate:"min=0,max=100" desc:"Share of the daily cost ceiling at which the console shows an alert on Levia (0: default 80)"`
	QueueAlert            int      `json:"queue_alert" yaml:"queue_alert" mapstructure:"queue_alert" validate:"min=0,max=10000" desc:"Number of queued qualifications at which the console shows an alert on Levia (0: default 50)"`
}

// keepMCPSecrets restores the credentials of MCP servers an update left empty (the console never shows them),
// matched by server name.
func (c *LeviaConfig) keepMCPSecrets(previous map[string]string) {
	for i, s := range c.CustomMCPServers {
		if s.AuthValue == "" {
			c.CustomMCPServers[i].AuthValue = previous[s.Name]
		}
	}
}

func (c *LeviaConfig) mcpSecrets() map[string]string {
	secrets := make(map[string]string, len(c.CustomMCPServers))
	for _, s := range c.CustomMCPServers {
		secrets[s.Name] = s.AuthValue
	}
	return secrets
}

func (c *LeviaConfig) Strip() any {
	cc := *c
	cc.GMalwarePassword = ""
	cc.LLMGatewayKey = ""
	cc.AnthropicAPIKey = ""
	cc.ClaudeOAuthToken = ""
	cc.KittAPIKey = ""
	cc.GES.Password = ""
	cc.CustomMCPServers = make([]LeviaMCPServer, len(c.CustomMCPServers))
	for i, s := range c.CustomMCPServers {
		s.AuthValue = ""
		cc.CustomMCPServers[i] = s
	}
	return cc
}
