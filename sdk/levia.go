package sdk

import (
	"encoding/json"
	"strings"
)

// LeviaConfig is the console-managed configuration of the Levia agent (GLIMPS Malware
// false positive / false negative qualification). Prompts, detailed rules and LLM
// gateway routes stay in the agent repository (prim.yaml); only the settings an
// operator changes day to day live here.
//
// Levia does not embed CommonConnectorConfig: it does not submit files, and the
// GLIMPS Malware expert API refuses "lite" submission tokens, so it authenticates
// with a dedicated service account (Tools.GMalware).
//
// Everything Levia relies on to read or act (MCP servers and services: GLIMPS Malware, GES, open search,
// scriptlab, MCP servers of the client) is set in one place, Tools: its URL, credentials and rights.
type LeviaConfig struct {
	Tools LeviaToolsConfig `json:"tools" yaml:"tools" mapstructure:"tools" desc:"Tools Levia relies on (MCP servers and services): where they are, how Levia authenticates, what it may do with them"`

	LLM LeviaLLMConfig `json:"llm" yaml:"llm" mapstructure:"llm" desc:"How Levia reaches its LLM: choose ONE provider and fill in only its fields (the others are ignored). kitt is apart: only for the steps whose model is a kitt model. Check with the Tools tab of Levia"`

	Trigger          string   `json:"trigger" yaml:"trigger" mapstructure:"trigger" validate:"required,oneof=manual autonomous both" desc:"Who launches a qualification: an analyst (manual), Levia itself (autonomous) or both"`
	SourceConnectors []string `json:"source_connectors" yaml:"source_connectors" mapstructure:"source_connectors" desc:"IDs of the connectors whose mitigations are qualified automatically (autonomous trigger); empty: every connector"`

	Actions        LeviaActionsConfig         `json:"actions" yaml:"actions" mapstructure:"actions" desc:"Who decides the actions proposed for each category"`
	Deepening      LeviaDeepeningConfig       `json:"deepening" yaml:"deepening" mapstructure:"deepening" desc:"Whether Levia runs its deepening proposals itself until it is confident enough to close the case"`
	Rules          LeviaRulesConfig           `json:"rules" yaml:"rules" mapstructure:"rules" desc:"Thresholds of the rule-based triage, applied before the agent"`
	RetryFailed    LeviaRetryFailedConfig     `json:"retry_failed" yaml:"retry_failed" mapstructure:"retry_failed" desc:"Automatic requalification of the qualifications in error, after a delay"`
	FalseNegatives LeviaCandidateSearchConfig `json:"false_negatives" yaml:"false_negatives" mapstructure:"false_negatives" desc:"Search of false negative candidates: clean or suspicious analyses (e.g. scores 0 to 999) that Levia qualifies on its own"`
	FalsePositives LeviaCandidateSearchConfig `json:"false_positives" yaml:"false_positives" mapstructure:"false_positives" desc:"Search of false positive candidates: malicious analyses (e.g. scores 1000 and above) that Levia qualifies on its own"`
	Models         LeviaModelsConfig          `json:"models" yaml:"models" mapstructure:"models" desc:"Model of each step. Providers anthropic and claude_subscription: claude-haiku, claude-sonnet, claude-opus. Provider gateway: the names of the gateway (e.g. anthropic/claude-sonnet-5.5 on OpenRouter). kitt: kitt-haiku, kitt-sonnet, kitt-opus or kitt/<model>"`
	Budgets        LeviaBudgetsConfig         `json:"budgets" yaml:"budgets" mapstructure:"budgets" desc:"Hard limits on cost, turns and duration"`

	Workers int  `json:"workers" yaml:"workers" mapstructure:"workers" validate:"min=1" desc:"Number of qualifications processed in parallel (applied without restart; a removed worker ends its current qualification first)"`
	Debug   bool `json:"debug" yaml:"debug" mapstructure:"debug" desc:"Enable debug log"`
}

// LLM providers: how every step whose model is not a kitt model reaches its LLM.
const (
	LeviaLLMAnthropic          = "anthropic"
	LeviaLLMClaudeSubscription = "claude_subscription"
	LeviaLLMGateway            = "gateway"
)

// LeviaLLMConfig is the LLM access of Levia: one provider, and only its fields are used. kitt serves the steps whose
// model is a kitt model, whatever the provider.
type LeviaLLMConfig struct {
	Provider string `json:"provider" yaml:"provider" mapstructure:"provider" validate:"required,oneof=anthropic claude_subscription gateway" desc:"anthropic: Anthropic API key (production without gateway); claude_subscription: Claude subscription token, development only; gateway: an LLM gateway in the Anthropic format (OpenRouter, LiteLLM...)"`
	// Stored encrypted by the console like the other connector secrets and pushed to the agent with its config.
	AnthropicAPIKey string `json:"anthropic_api_key,omitempty" yaml:"anthropic_api_key" mapstructure:"anthropic_api_key" password:"true" desc:"Provider anthropic only: Anthropic API key (sk-ant-api...)"`
	// Development only: it uses the subscription of the person who created it and its usage limits; costs are
	// estimates, not billed.
	ClaudeOAuthToken string          `json:"claude_oauth_token,omitempty" yaml:"claude_oauth_token" mapstructure:"claude_oauth_token" password:"true" desc:"Provider claude_subscription only (development): token from 'claude setup-token' (sk-ant-oat...)"`
	GatewayURL       string          `json:"gateway_url" yaml:"gateway_url" mapstructure:"gateway_url" validate:"omitempty,url" desc:"Provider gateway only: URL of the gateway, Anthropic format (e.g. https://openrouter.ai/api)"`
	GatewayKey       string          `json:"gateway_key,omitempty" yaml:"gateway_key" mapstructure:"gateway_key" password:"true" desc:"Provider gateway only: key of Levia on the gateway"`
	Kitt             LeviaKittConfig `json:"kitt" yaml:"kitt" mapstructure:"kitt" desc:"kitt (GLIMPS LLM server): only for the steps whose model is a kitt model (kitt-sonnet, kitt-haiku, kitt-opus, kitt/<model>); leave empty otherwise"`
}

// LeviaKittConfig is kitt, a LiteLLM gateway in front of the models of its provider.
type LeviaKittConfig struct {
	URL         string `json:"url" yaml:"url" mapstructure:"url" validate:"omitempty,url" desc:"kitt URL (e.g. https://kitt.glimps.lan)"`
	APIKey      string `json:"api_key,omitempty" yaml:"api_key" mapstructure:"api_key" password:"true" desc:"kitt API key of this agent (given by the kitt team)"`
	API         string `json:"api" yaml:"api" mapstructure:"api" validate:"omitempty,oneof=anthropic openai" desc:"anthropic (default): the agent calls the Anthropic route of kitt (LiteLLM /v1/messages) directly; openai: Levia translates to /v1/chat/completions itself"`
	CACert      string `json:"ca_cert" yaml:"ca_cert" mapstructure:"ca_cert" desc:"PEM certificate of the authority that signed the kitt certificate, when it is not a public one (pasted on one line is fine)"`
	NoCertCheck bool   `json:"no_cert_check" yaml:"no_cert_check" mapstructure:"no_cert_check" desc:"Disable certificate check for kitt (prefer the CA certificate)"`
}

// LeviaToolsConfig gathers the tools of Levia. The built-in ones keep their rules in the agent (GLIMPS Malware
// read-only, email body on approval); MCP servers of the client get rights per tool.
type LeviaToolsConfig struct {
	GMalware LeviaGMalwareTool `json:"gmalware" yaml:"gmalware" mapstructure:"gmalware" desc:"GLIMPS Malware, read through the GMalware MCP server embedded in Levia (read-only: nothing is submitted nor downloaded)"`
	GES      LeviaGESConfig    `json:"ges" yaml:"ges" mapstructure:"ges" desc:"Read access to GES (GLIMPS Email Security), to qualify the email mitigations of a GES connector"`
	// Go field names are the titles shown by the console: ExternalSearch and ArtifactLab, keys unchanged.
	ExternalSearch LeviaOpenSearchConfig `json:"open_search" yaml:"open_search" mapstructure:"open_search" desc:"External search on the web of hashes, IOCs and strings (mcp-opensearch service), with rights per kind of query"`
	ArtifactLab    LeviaScriptLabTool    `json:"scriptlab" yaml:"scriptlab" mapstructure:"scriptlab" desc:"Confined lab working on the artifacts (mcp-scriptlab service in front of cti-chain: script-lab, Ghidra, RePythonNET): targeted reverse once an analyst approved it, script analysis by multiscripts"`
	OpenCTI        LeviaOpenCTIConfig    `json:"opencti" yaml:"opencti" mapstructure:"opencti" desc:"OpenCTI of Levia: correlation and consultation during the qualifications and in the chat (read), enrichment with the qualification reports (written by Levia once approved)"`
	MCPServers     []LeviaMCPServer      `json:"mcp_servers" yaml:"mcp_servers" mapstructure:"mcp_servers" validate:"dive" desc:"MCP servers of the client (CMDB, EDR, SIEM, internal IOC base, sample warehouse) Levia may query; a tool not listed is refused"`
}

// LeviaGMalwareTool is the GLIMPS Malware account of Levia. The expert API refuses submission tokens: a
// dedicated service account is required.
type LeviaGMalwareTool struct {
	ExpertURL   string `json:"expert_url" yaml:"expert_url" mapstructure:"expert_url" validate:"required,url" desc:"GLIMPS Malware expert API URL (e.g. https://<instance>/api/expert)"`
	Username    string `json:"username" yaml:"username" mapstructure:"username" validate:"required" desc:"GLIMPS Malware service account dedicated to Levia (submission tokens are refused by the expert API)"`
	Password    string `json:"password,omitempty" yaml:"password" mapstructure:"password" password:"true" validate:"required" desc:"Password of the GLIMPS Malware service account"`
	NoCertCheck bool   `json:"no_cert_check" yaml:"no_cert_check" mapstructure:"no_cert_check" desc:"Disable certificate check for GLIMPS Malware"`
}

// LeviaMultiscriptsConfig reaches multiscripts, the script analysis agent of GLIMPS (chat completions endpoint).
// The scripts are read in the analysis chain and sent by mcp-scriptlab, which gets the URL and token from Levia.
type LeviaMultiscriptsConfig struct {
	Enabled     bool   `json:"enabled" yaml:"enabled" mapstructure:"enabled" desc:"Let Levia have scripts analysed by multiscripts, without validation (first pass included)"`
	URL         string `json:"url" yaml:"url" mapstructure:"url" validate:"omitempty,url" desc:"URL of multiscripts: the host (https://host:443), its API (…/v1) or the chat completions endpoint (…/v1/chat/completions)"`
	Token       string `json:"token,omitempty" yaml:"token" mapstructure:"token" password:"true" desc:"Bearer token of multiscripts"`
	NoCertCheck bool   `json:"no_cert_check" yaml:"no_cert_check" mapstructure:"no_cert_check" desc:"Disable certificate check for multiscripts"`
}

// LeviaScriptLabTool locates mcp-scriptlab, the only component that reaches cti-chain (through docker-proxy).
type LeviaScriptLabTool struct {
	URL          string                  `json:"url" yaml:"url" mapstructure:"url" validate:"omitempty,url" desc:"mcp-scriptlab endpoint (e.g. http://scriptlab:8000/mcp); empty: LEVIA_SCRIPTLAB_URL of the agent, else an approved reverse is recorded as waiting"`
	Multiscripts LeviaMultiscriptsConfig `json:"multiscripts" yaml:"multiscripts" mapstructure:"multiscripts" desc:"multiscripts, the script analysis agent of GLIMPS: Levia has scripts analysed on its own; the artifact lab reads them in the chain and sends them (never through Levia)"`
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

// LeviaOpenCTIConfig is the OpenCTI of Levia, reached through its GraphQL API with the token of a dedicated account.
// The agent only reads (correlation, consultation); the reports are written by the Levia service from the sheet, once
// the action opencti_report is approved (by an analyst, or by Levia in autonomous mode on high confidence).
type LeviaOpenCTIConfig struct {
	URL          string   `json:"url" yaml:"url" mapstructure:"url" validate:"omitempty,url" desc:"OpenCTI URL (e.g. https://opencti.example.glimps.re); empty: no OpenCTI"`
	PublicURL    string   `json:"public_url" yaml:"public_url" mapstructure:"public_url" validate:"omitempty,url" desc:"OpenCTI URL in the links shown in the console, as the analysts reach it (e.g. http://localhost:8080 when Levia reaches it at http://host.docker.internal:8080); empty: the URL above"`
	Token        string   `json:"token,omitempty" yaml:"token" mapstructure:"token" password:"true" desc:"API token of the OpenCTI account of Levia (read; write too for the enrichment)"`
	NoCertCheck  bool     `json:"no_cert_check" yaml:"no_cert_check" mapstructure:"no_cert_check" desc:"Disable certificate check for OpenCTI"`
	Enrichment   string   `json:"enrichment" yaml:"enrichment" mapstructure:"enrichment" validate:"omitempty,oneof=off validation autonomous" desc:"Publishing the qualification reports: off (read only), validation (default: an analyst approves each report) or autonomous (Levia publishes its high-confidence conclusions)"`
	Marking      string   `json:"marking" yaml:"marking" mapstructure:"marking" desc:"Marking of everything Levia writes, as defined in OpenCTI (default TLP:AMBER: the reports carry client data)"`
	Author       string   `json:"author" yaml:"author" mapstructure:"author" desc:"Identity that authors the reports in OpenCTI (default 'Levia (GLIMPS)'); Levia recognises its previous reports by it"`
	PublishCodes []string `json:"publish_codes" yaml:"publish_codes" mapstructure:"publish_codes" validate:"dive,oneof=VP-C VP-P RC FP-P FN-P RAS" desc:"Codes of the qualifications proposed for publication (default VP-C, VP-P, RC, FP-P, FN-P; a doubt not resolved is never published)"`
	Indicators   bool     `json:"indicators" yaml:"indicators" mapstructure:"indicators" desc:"Also create indicators (detection patterns) for the IoCs of malicious verdicts: they may feed the detection of the client"`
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
	URL            string   `json:"url" yaml:"url" mapstructure:"url" validate:"omitempty,url" desc:"mcp-opensearch endpoint (e.g. http://opensearch:8000/mcp); empty: LEVIA_OPENSEARCH_URL of the agent, else the search is off"`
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

// LeviaCandidateSearchConfig is a periodic search of GLIMPS Malware analyses whose score lies in a range, queued
// for qualification by Levia: false negative candidates (low scores) or false positive candidates (high scores).
type LeviaCandidateSearchConfig struct {
	Enabled  bool `json:"enabled" yaml:"enabled" mapstructure:"enabled" desc:"Periodically search GLIMPS Malware for candidates in the score range"`
	ScoreMin int  `json:"score_min" yaml:"score_min" mapstructure:"score_min" validate:"min=-2000,max=10000" desc:"Lowest score of a candidate analysis"`
	ScoreMax int  `json:"score_max" yaml:"score_max" mapstructure:"score_max" validate:"min=-2000,max=10000,gtefield=ScoreMin" desc:"Highest score of a candidate analysis"`
	// Period bounds: 1h (3600000000000 ns) to 30 days (2592000000000000 ns)
	Period Duration `json:"period" yaml:"period" mapstructure:"period" validate:"min=3600000000000,max=2592000000000000" desc:"How far back to search, from 1h to 720h (e.g. '24h')"`
	// Frequency bounds: 1m (60000000000 ns) to 24h (86400000000000 ns)
	Frequency     Duration `json:"frequency" yaml:"frequency" mapstructure:"frequency" validate:"min=60000000000,max=86400000000000" desc:"Interval between two searches, from 1m to 24h (e.g. '1h'); applied from the next search"`
	Submitters    []string `json:"submitters" yaml:"submitters" mapstructure:"submitters" desc:"GLIMPS Malware submitters to watch (one submission token per managed connector); empty: every analysis the Levia account can see"`
	MaxCandidates int      `json:"max_candidates" yaml:"max_candidates" mapstructure:"max_candidates" validate:"min=1,max=200" desc:"Maximum number of candidates queued by one search"`
}

// LeviaRetryFailedConfig requalifies the qualifications in error (LLM or GLIMPS Malware unreachable, budget,
// credentials fixed since) once the delay has passed since their failure, a bounded number of times.
type LeviaRetryFailedConfig struct {
	Enabled bool `json:"enabled" yaml:"enabled" mapstructure:"enabled" desc:"Requalify automatically the qualifications in error"`
	// Delay bounds: 5m (300000000000 ns) to 7 days (604800000000000 ns); 0: default 1h
	Delay      Duration `json:"delay" yaml:"delay" mapstructure:"delay" validate:"omitempty,min=300000000000,max=604800000000000" desc:"Time between the failure and the requalification attempt, from 5m to 168h (e.g. '1h'; empty: 1h)"`
	MaxRetries int      `json:"max_retries" yaml:"max_retries" mapstructure:"max_retries" validate:"min=0,max=10" desc:"Maximum number of automatic requalifications of one qualification (0: default 3); beyond, it stays in error for an analyst"`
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
	for i, s := range c.Tools.MCPServers {
		if s.AuthValue == "" {
			c.Tools.MCPServers[i].AuthValue = previous[s.Name]
		}
	}
}

func (c *LeviaConfig) mcpSecrets() map[string]string {
	secrets := make(map[string]string, len(c.Tools.MCPServers))
	for _, s := range c.Tools.MCPServers {
		secrets[s.Name] = s.AuthValue
	}
	return secrets
}

func (c *LeviaConfig) Strip() any {
	cc := *c
	cc.Tools.GMalware.Password = ""
	cc.LLM.GatewayKey = ""
	cc.LLM.AnthropicAPIKey = ""
	cc.LLM.ClaudeOAuthToken = ""
	cc.LLM.Kitt.APIKey = ""
	cc.Tools.GES.Password = ""
	cc.Tools.ArtifactLab.Multiscripts.Token = ""
	cc.Tools.OpenCTI.Token = ""
	cc.Tools.MCPServers = make([]LeviaMCPServer, len(c.Tools.MCPServers))
	for i, s := range c.Tools.MCPServers {
		s.AuthValue = ""
		cc.Tools.MCPServers[i] = s
	}
	return cc
}

// leviaLegacyTools are the places of the tools before the Tools section (v0.4): a config stored or sent in that
// format is moved into Tools when it is read, and written back in the new format at the next save.
type leviaLegacyTools struct {
	GMalwareExpertURL   *string         `json:"gmalware_expert_url"`
	GMalwareUsername    *string         `json:"gmalware_username"`
	GMalwarePassword    *string         `json:"gmalware_password"`
	GMalwareNoCertCheck *bool           `json:"gmalware_no_cert_check"`
	GES                 json.RawMessage `json:"ges"`
	OpenSearch          json.RawMessage `json:"open_search"`
	CustomMCPServers    json.RawMessage `json:"custom_mcp_servers"`
}

// leviaLegacyLLM are the places of the LLM settings before the LLM section (v0.5): moved into LLM when read, with
// the provider deduced from what was set, in the order the agent used (gateway, subscription token, API key).
type leviaLegacyLLM struct {
	LLMGatewayURL    *string `json:"llm_gateway_url"`
	LLMGatewayKey    *string `json:"llm_gateway_key"`
	AnthropicAPIKey  *string `json:"anthropic_api_key"`
	ClaudeOAuthToken *string `json:"claude_oauth_token"`
	KittURL          *string `json:"kitt_url"`
	KittAPIKey       *string `json:"kitt_api_key"`
	KittAPI          *string `json:"kitt_api"`
	KittCACert       *string `json:"kitt_ca_cert"`
	KittNoCertCheck  *bool   `json:"kitt_no_cert_check"`
	LLM              *struct {
		Provider *string `json:"provider"`
	} `json:"llm"`
}

// leviaOAuthPrefix starts the Claude subscription tokens (claude setup-token); API keys start with sk-ant-api.
const leviaOAuthPrefix = "sk-ant-oat"

func setIf[T any](dst *T, src *T) bool {
	if src == nil {
		return false
	}
	*dst = *src
	return true
}

func (c *LeviaConfig) migrateLLM(legacy leviaLegacyLLM) {
	l := &c.LLM
	found := false
	for _, set := range []bool{
		setIf(&l.GatewayURL, legacy.LLMGatewayURL),
		setIf(&l.GatewayKey, legacy.LLMGatewayKey),
		setIf(&l.AnthropicAPIKey, legacy.AnthropicAPIKey),
		setIf(&l.ClaudeOAuthToken, legacy.ClaudeOAuthToken),
		setIf(&l.Kitt.URL, legacy.KittURL),
		setIf(&l.Kitt.APIKey, legacy.KittAPIKey),
		setIf(&l.Kitt.API, legacy.KittAPI),
		setIf(&l.Kitt.CACert, legacy.KittCACert),
		setIf(&l.Kitt.NoCertCheck, legacy.KittNoCertCheck),
	} {
		found = found || set
	}
	if !found {
		return
	}
	// a subscription token pasted in the API key field (the agent accepted it there)
	if l.ClaudeOAuthToken == "" && strings.HasPrefix(l.AnthropicAPIKey, leviaOAuthPrefix) {
		l.ClaudeOAuthToken, l.AnthropicAPIKey = l.AnthropicAPIKey, ""
	}
	if legacy.LLM != nil && legacy.LLM.Provider != nil {
		return // the provider was chosen explicitly
	}
	switch {
	case l.GatewayURL != "":
		l.Provider = LeviaLLMGateway
	case l.ClaudeOAuthToken != "":
		l.Provider = LeviaLLMClaudeSubscription
	default:
		l.Provider = LeviaLLMAnthropic
	}
}

// UnmarshalJSON decodes into the current value (fields absent from data are kept, as for any update) and moves
// the tools found at their v0.4 places into Tools, and the LLM settings found at their v0.5 places into LLM.
func (c *LeviaConfig) UnmarshalJSON(data []byte) error {
	type plain LeviaConfig
	if err := json.Unmarshal(data, (*plain)(c)); err != nil {
		return err
	}
	var legacyLLM leviaLegacyLLM
	if err := json.Unmarshal(data, &legacyLLM); err != nil {
		return err
	}
	c.migrateLLM(legacyLLM)
	var legacy leviaLegacyTools
	if err := json.Unmarshal(data, &legacy); err != nil {
		return err
	}
	if legacy.GMalwareExpertURL != nil {
		c.Tools.GMalware.ExpertURL = *legacy.GMalwareExpertURL
	}
	if legacy.GMalwareUsername != nil {
		c.Tools.GMalware.Username = *legacy.GMalwareUsername
	}
	if legacy.GMalwarePassword != nil {
		c.Tools.GMalware.Password = *legacy.GMalwarePassword
	}
	if legacy.GMalwareNoCertCheck != nil {
		c.Tools.GMalware.NoCertCheck = *legacy.GMalwareNoCertCheck
	}
	if len(legacy.GES) > 0 {
		if err := json.Unmarshal(legacy.GES, &c.Tools.GES); err != nil {
			return err
		}
	}
	if len(legacy.OpenSearch) > 0 {
		if err := json.Unmarshal(legacy.OpenSearch, &c.Tools.ExternalSearch); err != nil {
			return err
		}
	}
	// multiscripts was a tool of its own before it moved into the artifact lab (tools.scriptlab.multiscripts)
	var early struct {
		Tools struct {
			Multiscripts *LeviaMultiscriptsConfig `json:"multiscripts"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(data, &early); err != nil {
		return err
	}
	if ms := early.Tools.Multiscripts; ms != nil && c.Tools.ArtifactLab.Multiscripts == (LeviaMultiscriptsConfig{}) {
		c.Tools.ArtifactLab.Multiscripts = *ms
	}
	if len(legacy.CustomMCPServers) > 0 {
		c.Tools.MCPServers = nil
		if err := json.Unmarshal(legacy.CustomMCPServers, &c.Tools.MCPServers); err != nil {
			return err
		}
	}
	return nil
}

// leviaSendsMCPServers reports whether an update carries the list of MCP servers (tools.mcp_servers, or
// custom_mcp_servers in the v0.4 format).
func leviaSendsMCPServers(raw json.RawMessage) bool {
	var keys struct {
		Tools struct {
			MCPServers json.RawMessage `json:"mcp_servers"`
		} `json:"tools"`
		CustomMCPServers json.RawMessage `json:"custom_mcp_servers"`
	}
	if json.Unmarshal(raw, &keys) != nil {
		return false
	}
	return len(keys.Tools.MCPServers) > 0 || len(keys.CustomMCPServers) > 0
}
