package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/glimps-re/connector-integration/sdk/events"
)

func TestLeviaConnectorType(t *testing.T) {
	loader, err := NewConnectorsTypesLoader(false)
	if err != nil {
		t.Fatalf("NewConnectorsTypesLoader() error = %v", err)
	}
	levia, err := loader.GetConnectorType(LeviaKey)
	if err != nil {
		t.Fatalf("GetConnectorType(levia) error = %v", err)
	}
	if levia.Kind != KindAgent {
		t.Errorf("levia kind = %q, want %q", levia.Kind, KindAgent)
	}
	if !levia.DockerCompose || levia.Logo == "" {
		t.Errorf("levia docker compose = %v, logo set = %v, want both", levia.DockerCompose, levia.Logo != "")
	}
	host, err := loader.GetConnectorType(HostKey)
	if err != nil {
		t.Fatalf("GetConnectorType(host) error = %v", err)
	}
	if host.Kind != KindConnector {
		t.Errorf("host kind = %q, want default %q", host.Kind, KindConnector)
	}

	fields := map[string]ConfigField{}
	for _, f := range levia.Configs {
		fields[f.Key] = f
	}
	for _, legacy := range []string{"gmalware_expert_url", "gmalware_password", "ges", "open_search", "custom_mcp_servers"} {
		if _, ok := fields[legacy]; ok {
			t.Errorf("%s is shown at the root, want it in tools only", legacy)
		}
	}
	tools := map[string]ConfigField{}
	for _, f := range fields["tools"].Properties {
		tools[f.Key] = f
	}
	for _, key := range []string{"gmalware", "ges", "open_search", "scriptlab", "mcp_servers"} {
		if _, ok := tools[key]; !ok {
			t.Errorf("tools.%s missing from the schema", key)
		}
	}
	gmalware := map[string]ConfigField{}
	for _, f := range tools["gmalware"].Properties {
		gmalware[f.Key] = f
	}
	if f := gmalware["token"]; !f.Password || f.Required {
		t.Errorf("tools.gmalware.token = %+v, want an optional password field", f)
	}
	if _, ok := gmalware["connector_url"]; !ok {
		t.Error("tools.gmalware.connector_url missing from the schema")
	}
	for _, gone := range []string{"expert_url", "username", "password"} {
		if _, ok := gmalware[gone]; ok {
			t.Errorf("tools.gmalware.%s still in the schema: the GLIMPS Malware connector holds the accounts", gone)
		}
	}
	for _, gone := range []string{"false_negatives", "false_positives"} {
		if _, ok := fields[gone]; ok {
			t.Errorf("%s still in the Levia schema: the searches moved to the GLIMPS Malware connector", gone)
		}
	}
	if f := fields["trigger"]; len(f.Enum) != 3 {
		t.Errorf("trigger enum = %v, want manual autonomous both", f.Enum)
	}
	llm := map[string]ConfigField{}
	for _, f := range fields["llm"].Properties {
		llm[f.Key] = f
	}
	if f := llm["anthropic_api_key"]; !f.Password || f.Required {
		t.Errorf("llm.anthropic_api_key = %+v, want an optional password field", f)
	}
	if f := llm["provider"]; len(f.Enum) != 3 || f.DefaultValue != "anthropic" {
		t.Errorf("llm.provider = %+v, want 3 providers, anthropic by default", f)
	}
	if _, old := fields["llm_gateway_url"]; old {
		t.Error("llm_gateway_url must have moved into llm")
	}
	if f := fields["workers"]; !f.Reconfigurable {
		t.Error("workers must be reconfigurable (Levia resizes its workers on a new config)")
	}
	budgets := map[string]ConfigField{}
	for _, f := range fields["budgets"].Properties {
		budgets[f.Key] = f
	}
	if f := budgets["max_cost_usd_per_analysis"]; f.Type != Number || f.DefaultValue != float64(2) {
		t.Errorf("max_cost_usd_per_analysis = %+v, want number defaulting to 2", f)
	}
}

func TestLeviaConfig(t *testing.T) {
	valid := `{"tools":{"gmalware":{"connector_url":"http://gmalware:8000","token":"secret"},"scriptlab":{"multiscripts":{"enabled":true,"url":"https://ms.example/v1/chat/completions","token":"ms-token"}}},"llm":{"provider":"gateway","gateway_url":"https://openrouter.ai/api","gateway_key":"sk-virtual","anthropic_api_key":"sk-ant","claude_oauth_token":"oauth","kitt":{"url":"https://kitt.glimps.lan","api_key":"kitt-key"}}}`
	t.Run("defaults are valid once the account is set", func(t *testing.T) {
		config, err := BindAndValidateConfig(LeviaKey, json.RawMessage(valid))
		if err != nil {
			t.Fatalf("BindAndValidateConfig() error = %v", err)
		}
		stripped, ok := config.(ConfigStripper).Strip().(LeviaConfig)
		if !ok {
			t.Fatal("Strip() must return a LeviaConfig")
		}
		if stripped.Tools.GMalware.Token != "" || stripped.LLM.GatewayKey != "" || stripped.LLM.AnthropicAPIKey != "" || stripped.LLM.ClaudeOAuthToken != "" || stripped.LLM.Kitt.APIKey != "" || stripped.Tools.ArtifactLab.Multiscripts.Token != "" {
			t.Errorf("Strip() kept a secret: %+v", stripped)
		}
		if p, _ := config.(*LeviaConfig); p.Tools.GMalware.Token != "secret" || p.Tools.ArtifactLab.Multiscripts.Token != "ms-token" {
			t.Error("Strip() must not modify the original config")
		}
	})
	t.Run("unknown provider", func(t *testing.T) {
		raw := `{"tools":{"gmalware":{"connector_url":"http://gmalware:8000","token":"secret"}},"llm":{"provider":"openai"}}`
		if _, err := BindAndValidateConfig(LeviaKey, json.RawMessage(raw)); err == nil {
			t.Error("BindAndValidateConfig(provider openai) want error")
		}
	})
	t.Run("invalid connector address", func(t *testing.T) {
		if _, err := BindAndValidateConfig(LeviaKey, json.RawMessage(`{"tools":{"gmalware":{"connector_url":"gmalware"}}}`)); err == nil {
			t.Error("BindAndValidateConfig() want error")
		}
	})
	t.Run("retry of failed qualifications", func(t *testing.T) {
		config, err := BindAndValidateConfig(LeviaKey, json.RawMessage(valid))
		if err != nil {
			t.Fatal(err)
		}
		if c := config.(*LeviaConfig); c.RetryFailed.Enabled || time.Duration(c.RetryFailed.Delay) != time.Hour || c.RetryFailed.MaxRetries != 3 {
			t.Errorf("RetryFailed defaults = %+v, want disabled, 1h, 3", c.RetryFailed)
		}
		if _, err = PatchConfig(LeviaKey, config, json.RawMessage(`{"retry_failed":{"enabled":true,"delay":"30m","max_retries":5}}`)); err != nil {
			t.Errorf("PatchConfig(retry_failed) error = %v", err)
		}
		for _, bad := range []string{`{"retry_failed":{"delay":"1m"}}`, `{"retry_failed":{"delay":"200h"}}`, `{"retry_failed":{"max_retries":11}}`} {
			if _, err = PatchConfig(LeviaKey, config, json.RawMessage(bad)); err == nil {
				t.Errorf("PatchConfig(%s) want error", bad)
			}
		}
	})
	t.Run("invalid trigger", func(t *testing.T) {
		config, err := BindAndValidateConfig(LeviaKey, json.RawMessage(valid))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = PatchConfig(LeviaKey, config, json.RawMessage(`{"trigger":"sometimes"}`)); err == nil {
			t.Error("PatchConfig() want error")
		}
	})
}

type agentMock struct {
	connectorMock
	qualify func(ctx context.Context, content QualifyActionContent) error
	resolve func(ctx context.Context, content ResolveActionContent) error
}

func (a agentMock) Qualify(ctx context.Context, content QualifyActionContent) error {
	return a.qualify(ctx, content)
}

func (a agentMock) ResolveAction(ctx context.Context, content ResolveActionContent) error {
	return a.resolve(ctx, content)
}

func (a agentMock) Deepen(ctx context.Context, content DeepenActionContent) error {
	return nil
}

func (a agentMock) Chat(ctx context.Context, content ChatActionContent) error {
	return nil
}

func (a agentMock) CheckTools(ctx context.Context, content CheckToolsActionContent) error {
	return nil
}

func (a agentMock) OverrideVerdict(ctx context.Context, content OverrideVerdictActionContent) error {
	return nil
}

type connectorMock struct{}

func (connectorMock) Start(ctx context.Context) error                             { return nil }
func (connectorMock) Stop(ctx context.Context) error                              { return nil }
func (connectorMock) Configure(ctx context.Context, config json.RawMessage) error { return nil }
func (connectorMock) Restore(ctx context.Context, r RestoreActionContent) error   { return nil }
func (connectorMock) Status() ConnectorStatus                                     { return Started }

func TestHandleAgentTask(t *testing.T) {
	qualify := `{"qualification_id":"q1","source_connector_id":"c1","element_id":"e1","sha256":"abc","trigger":"manual","reason":"malware"}`
	var gotQualify QualifyActionContent
	var gotResolve ResolveActionContent
	agent := agentMock{
		qualify: func(ctx context.Context, content QualifyActionContent) error {
			gotQualify = content
			return nil
		},
		resolve: func(ctx context.Context, content ResolveActionContent) error {
			gotResolve = content
			if content.ActionID == "boom" {
				return errors.New("boom")
			}
			return nil
		},
	}
	tests := []struct {
		name      string
		connector Connector
		task      Task
		wantErr   bool
	}{
		{name: "qualify", connector: agent, task: Task{Action: ActionQualify, Content: json.RawMessage(qualify)}},
		{name: "qualify missing sha256", connector: agent, task: Task{Action: ActionQualify, Content: json.RawMessage(`{"qualification_id":"q1","source_connector_id":"c1","element_id":"e1","trigger":"manual"}`)}, wantErr: true},
		{name: "qualify bad trigger", connector: agent, task: Task{Action: ActionQualify, Content: json.RawMessage(`{"qualification_id":"q1","source_connector_id":"c1","element_id":"e1","sha256":"abc","trigger":"later"}`)}, wantErr: true},
		{name: "resolve", connector: agent, task: Task{Action: ActionResolveAction, Content: json.RawMessage(`{"qualification_id":"q1","action_id":"a1","decision":"approved","author":"alice"}`)}},
		{name: "resolve bad decision", connector: agent, task: Task{Action: ActionResolveAction, Content: json.RawMessage(`{"qualification_id":"q1","action_id":"a1","decision":"maybe"}`)}, wantErr: true},
		{name: "resolve agent error", connector: agent, task: Task{Action: ActionResolveAction, Content: json.RawMessage(`{"qualification_id":"q1","action_id":"boom","decision":"rejected"}`)}, wantErr: true},
		{name: "not an agent", connector: connectorMock{}, task: Task{Action: ActionQualify, Content: json.RawMessage(qualify)}, wantErr: true},
		{name: "invalid json", connector: agent, task: Task{Action: ActionQualify, Content: json.RawMessage(`{`)}, wantErr: true},
		{name: "deepen", connector: agent, task: Task{Action: ActionDeepen, Content: json.RawMessage(`{"qualification_id":"q1","action_id":"manual-reverse-1","type":"reverse","author":"bob"}`)}},
		{name: "chat", connector: agent, task: Task{Action: ActionChat, Content: json.RawMessage(`{"conversation_id":"c1","message_id":"m2","text":"synthèse ?","history":[{"role":"user","text":"bonjour"}]}`)}},
		{name: "chat without text", connector: agent, task: Task{Action: ActionChat, Content: json.RawMessage(`{"conversation_id":"c1","message_id":"m2"}`)}, wantErr: true},
		{name: "check tools", connector: agent, task: Task{Action: ActionCheckTools, Content: json.RawMessage(`{"check_id":"k1","requested_by":"alice"}`)}},
		{name: "check tools without id", connector: agent, task: Task{Action: ActionCheckTools, Content: json.RawMessage(`{}`)}, wantErr: true},
		{name: "override verdict", connector: agent, task: Task{Action: ActionOverrideVerdict, Content: json.RawMessage(`{"qualification_id":"q1","category":"fp_detected","confidence":"high","author":"alice","report":true}`)}},
		{name: "override verdict failed category", connector: agent, task: Task{Action: ActionOverrideVerdict, Content: json.RawMessage(`{"qualification_id":"q1","category":"failed"}`)}, wantErr: true},
		{name: "override verdict unknown category", connector: agent, task: Task{Action: ActionOverrideVerdict, Content: json.RawMessage(`{"qualification_id":"q1","category":"maybe"}`)}, wantErr: true},
		{name: "deepen non deepening type", connector: agent, task: Task{Action: ActionDeepen, Content: json.RawMessage(`{"qualification_id":"q1","action_id":"a","type":"restore"}`)}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ConnectorManagerClient{}.handleAgentTask(t.Context(), tt.connector, tt.task)
			if (got != "") != tt.wantErr {
				t.Errorf("handleAgentTask() = %q, wantErr %v", got, tt.wantErr)
			}
		})
	}
	if gotQualify.SHA256 != "abc" || gotQualify.Reason != events.ReasonMalware || gotQualify.Trigger != events.TriggerManual {
		t.Errorf("qualify content = %+v", gotQualify)
	}
	if gotResolve.QualificationID != "q1" {
		t.Errorf("resolve content = %+v", gotResolve)
	}
}

func TestQualificationEventValidation(t *testing.T) {
	v, err := DefaultValidator()
	if err != nil {
		t.Fatal(err)
	}
	ok := events.QualificationEvent{
		ID: "q1", Status: events.QualificationAwaitingValidation, SHA256: "abc", Trigger: events.TriggerAutonomous,
		Category: events.CategoryFPDetected, Confidence: events.ConfidenceMedium,
		ProposedActions: []events.ProposedAction{{ID: "a1", Type: events.ProposedRestore, Status: events.ActionStatusProposed}},
	}
	if err = v.Validate(ok); err != nil {
		t.Errorf("Validate(valid event) error = %v", err)
	}
	running := events.QualificationEvent{ID: "q1", Status: events.QualificationRunning, SHA256: "abc", Trigger: events.TriggerManual}
	if err = v.Validate(running); err != nil {
		t.Errorf("Validate(running event without category) error = %v", err)
	}
	bad := ok
	bad.Category = "fp"
	if err = v.Validate(bad); err == nil {
		t.Error("Validate(bad category) want error")
	}
	badAction := ok
	badAction.ProposedActions = []events.ProposedAction{{ID: "a1", Type: "reboot", Status: events.ActionStatusProposed}}
	if err = v.Validate(badAction); err == nil {
		t.Error("Validate(bad proposed action type) want error")
	}
}

func TestLeviaConfig_CustomMCPSecrets(t *testing.T) {
	raw := `{"tools":{"gmalware":{"connector_url":"http://gmalware:8000","token":"secret"},
		"mcp_servers":[{"name":"cmdb","url":"https://cmdb.example/mcp","auth_value":"Bearer t1","autonomous_tools":["host_owner"]},
		{"name":"edr","url":"https://edr.example/mcp","auth_value":"Bearer t2"}]}}`
	config, err := BindAndValidateConfig(LeviaKey, json.RawMessage(raw))
	if err != nil {
		t.Fatalf("BindAndValidateConfig() error = %v", err)
	}
	stripped, _ := config.(ConfigStripper).Strip().(LeviaConfig)
	for _, s := range stripped.Tools.MCPServers {
		if s.AuthValue != "" {
			t.Errorf("Strip() kept the credential of %s", s.Name)
		}
	}
	if config.(*LeviaConfig).Tools.MCPServers[0].AuthValue != "Bearer t1" {
		t.Fatal("Strip() must not modify the original config")
	}

	// the console sends the list back without credentials, edr removed, a server added, a tool added to cmdb
	patch := `{"tools":{"mcp_servers":[{"name":"cmdb","url":"https://cmdb.example/mcp","autonomous_tools":["host_owner","host_users"]},
		{"name":"siem","url":"https://siem.example/mcp","auth_value":"Bearer t3"}]}}`
	patched, err := PatchConfig(LeviaKey, config, json.RawMessage(patch))
	if err != nil {
		t.Fatalf("PatchConfig() error = %v", err)
	}
	servers := patched.(*LeviaConfig).Tools.MCPServers
	if len(servers) != 2 || servers[0].AuthValue != "Bearer t1" || len(servers[0].AutonomousTools) != 2 || servers[1].AuthValue != "Bearer t3" {
		t.Errorf("patched servers = %+v", servers)
	}

	// an update that does not send the list keeps it
	kept, err := PatchConfig(LeviaKey, patched, json.RawMessage(`{"debug":true}`))
	if err != nil || len(kept.(*LeviaConfig).Tools.MCPServers) != 2 || kept.(*LeviaConfig).Tools.GMalware.Token != "secret" {
		t.Errorf("list lost by an unrelated update: %+v, %v", kept, err)
	}
}

func TestGESConfig(t *testing.T) {
	config, err := BindAndValidateConfig(GESKey, json.RawMessage(`{"ges_url":"https://ges.example","ges_username":"svc","ges_password":"secret"}`))
	if err != nil {
		t.Fatalf("BindAndValidateConfig() error = %v", err)
	}
	c := config.(*GESConfig)
	if len(c.Verdicts) != 2 || c.MaxPerPoll != 500 || c.PollInterval.String() == "" {
		t.Errorf("defaults = %+v", c)
	}
	if c.Strip().(GESConfig).GESPassword != "" {
		t.Error("Strip() kept the password")
	}
	if _, err = BindAndValidateConfig(GESKey, json.RawMessage(`{"ges_url":"https://ges.example","ges_username":"svc","ges_password":"x","verdicts":["clean"]}`)); err == nil {
		t.Error("verdict clean must be refused")
	}
}

func TestEmailQualificationWithoutSHA256(t *testing.T) {
	validator, err := DefaultValidator()
	if err != nil {
		t.Fatal(err)
	}
	email := QualifyActionContent{QualificationID: "q", SourceConnectorID: "ges", ElementID: "e1", InfoType: events.InfoTypeEmail, Trigger: events.TriggerManual}
	if err = validator.Validate(email); err != nil {
		t.Errorf("email without sha256 refused: %v", err)
	}
	file := email
	file.InfoType = events.InfoTypeFile
	if err = validator.Validate(file); err == nil {
		t.Error("file without sha256 must be refused")
	}
	ev := events.QualificationEvent{ID: "q", Status: events.QualificationPending, ElementID: "e1", Trigger: events.TriggerManual}
	if err = validator.Validate(ev); err != nil {
		t.Errorf("email qualification event refused: %v", err)
	}
	ev.ElementID = ""
	if err = validator.Validate(ev); err == nil {
		t.Error("an event with neither sha256 nor element id must be refused")
	}
	c := LeviaConfig{Tools: LeviaToolsConfig{GES: LeviaGESConfig{URL: "https://ges", Password: "secret"}}}
	if c.Strip().(LeviaConfig).Tools.GES.Password != "" {
		t.Error("Strip() kept the GES password")
	}
}

func TestLeviaConfig_CustomMCPTransport(t *testing.T) {
	account := `"gmalware":{"connector_url":"http://gmalware:8000","token":"secret"}`
	for transport, ok := range map[string]bool{``: true, `"transport":"http",`: true, `"transport":"sse",`: true, `"transport":"stdio",`: false} {
		raw := `{"tools":{` + account + `,"mcp_servers":[{"name":"misp",` + transport + `"url":"http://misp.example/sse"}]}}`
		_, err := BindAndValidateConfig(LeviaKey, json.RawMessage(raw))
		if (err == nil) != ok {
			t.Errorf("transport %q: error = %v, want valid %v", transport, err, ok)
		}
	}
}

// A config stored or sent in the v0.4 format (tools at the root) is read into Tools, and written back in the
// new format.
func TestLeviaConfig_LegacyToolsMigrated(t *testing.T) {
	legacy := `{"gmalware_expert_url":"https://gmalware.example","gmalware_username":"svc","gmalware_password":"secret",
		"gmalware_no_cert_check":true,"ges":{"url":"https://ges.example","username":"levia","password":"g"},
		"open_search":{"enabled":true,"hash":"autonomous","max_queries":5},
		"custom_mcp_servers":[{"name":"genius","url":"http://genius:8000/mcp","auth_value":"k","autonomous_tools":["search_samples"]}]}`
	config, err := BindAndValidateConfig(LeviaKey, json.RawMessage(legacy))
	if err != nil {
		t.Fatalf("BindAndValidateConfig(v0.4 config) error = %v", err)
	}
	tools := config.(*LeviaConfig).Tools
	// the GLIMPS Malware account of v0.4 is dropped: the GLIMPS Malware connector holds the accounts
	if tools.GMalware != (LeviaGMalwareTool{}) {
		t.Errorf("tools.gmalware = %+v, want empty", tools.GMalware)
	}
	if tools.GES.Password != "g" || !tools.ExternalSearch.Enabled || tools.ExternalSearch.MaxQueries != 5 {
		t.Errorf("tools.ges = %+v, tools.open_search = %+v", tools.GES, tools.ExternalSearch)
	}
	if len(tools.MCPServers) != 1 || tools.MCPServers[0].AuthValue != "k" {
		t.Errorf("tools.mcp_servers = %+v", tools.MCPServers)
	}
	out, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]json.RawMessage
	if err = json.Unmarshal(out, &keys); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"gmalware_expert_url", "ges", "open_search", "custom_mcp_servers"} {
		if _, ok := keys[k]; ok {
			t.Errorf("%s written back at the root", k)
		}
	}

	// an update in the v0.4 format still replaces the list and keeps the credentials not sent
	patched, err := PatchConfig(LeviaKey, config, json.RawMessage(`{"custom_mcp_servers":[{"name":"genius","url":"http://genius:8000/mcp"}]}`))
	if err != nil {
		t.Fatalf("PatchConfig(v0.4 update) error = %v", err)
	}
	if servers := patched.(*LeviaConfig).Tools.MCPServers; len(servers) != 1 || servers[0].AuthValue != "k" || len(servers[0].AutonomousTools) != 0 {
		t.Errorf("patched servers = %+v", servers)
	}
}

func TestToolsCheckEventValidation(t *testing.T) {
	v, err := DefaultValidator()
	if err != nil {
		t.Fatal(err)
	}
	ok := events.ToolsCheckEvent{CheckID: "k1", Trigger: "manual", Status: "done", Tools: []events.ToolCheck{
		{Name: "gmalware", Kind: "builtin", Status: "ok", LatencyMS: 120},
		{Name: "misp", Kind: "mcp_server", Status: "error", Error: "unreachable"},
		{Name: "ges", Kind: "builtin", Status: "not_configured"},
		{Name: "claude_oauth", Kind: "llm", Status: "skipped", Models: []events.ModelCheck{
			{Step: "qualification", Configured: "claude-sonnet", Sent: "claude-sonnet-5-5", Status: "skipped"},
		}},
	}}
	if err = v.Validate(ok); err != nil {
		t.Errorf("Validate(tools check) error = %v", err)
	}
	bad := ok
	bad.Tools = []events.ToolCheck{{Name: "gmalware", Kind: "builtin", Status: "maybe"}}
	if err = v.Validate(bad); err == nil {
		t.Error("Validate(tool status maybe) want error")
	}
	bad = ok
	bad.Tools = []events.ToolCheck{{Name: "kitt", Kind: "llm", Status: "ok", Models: []events.ModelCheck{{Step: "reverse"}}}}
	if err = v.Validate(bad); err == nil {
		t.Error("Validate(model without status) want error")
	}
	bad = ok
	bad.Trigger = "cron"
	if err = v.Validate(bad); err == nil {
		t.Error("Validate(trigger cron) want error")
	}
}

func TestSkillsEventValidation(t *testing.T) {
	v, err := DefaultValidator()
	if err != nil {
		t.Fatal(err)
	}
	ok := events.SkillsEvent{Time: 1, Version: "abc", Skills: []events.Skill{
		{Name: "reading", Description: "reads an analysis", Files: []events.SkillFile{
			{Path: "SKILL.md", Content: "# Reading"},
			{Path: "references/engines.md", Content: "engines"},
		}},
	}}
	if err = v.Validate(ok); err != nil {
		t.Errorf("Validate(skills) error = %v", err)
	}
	bad := ok
	bad.Skills = []events.Skill{{Description: "no name"}}
	if err = v.Validate(bad); err == nil {
		t.Error("Validate(skill without name) want error")
	}
	bad = ok
	bad.Skills = []events.Skill{{Name: "x", Files: []events.SkillFile{{Content: "no path"}}}}
	if err = v.Validate(bad); err == nil {
		t.Error("Validate(file without path) want error")
	}
}

func TestLeviaLLMMigration(t *testing.T) {
	account := `"tools":{"gmalware":{"connector_url":"http://gmalware:8000","token":"secret"}}`
	tests := []struct {
		name, raw, provider string
		check               func(LeviaLLMConfig) bool
	}{
		{"gateway wins as before", `{` + account + `,"llm_gateway_url":"https://openrouter.ai/api/v1","llm_gateway_key":"k","claude_oauth_token":"sk-ant-oat01-x"}`,
			LeviaLLMGateway, func(l LeviaLLMConfig) bool {
				return l.GatewayURL == "https://openrouter.ai/api/v1" && l.GatewayKey == "k"
			}},
		{"subscription token", `{` + account + `,"claude_oauth_token":"sk-ant-oat01-x","anthropic_api_key":"sk-ant-api03-y"}`,
			LeviaLLMClaudeSubscription, func(l LeviaLLMConfig) bool { return l.AnthropicAPIKey == "sk-ant-api03-y" }},
		{"token pasted in the API key field", `{` + account + `,"anthropic_api_key":"sk-ant-oat01-x"}`,
			LeviaLLMClaudeSubscription, func(l LeviaLLMConfig) bool { return l.ClaudeOAuthToken == "sk-ant-oat01-x" && l.AnthropicAPIKey == "" }},
		{"API key and kitt", `{` + account + `,"anthropic_api_key":"sk-ant-api03-y","kitt_url":"https://kitt.glimps.lan","kitt_api_key":"kk","kitt_api":"openai","kitt_no_cert_check":true}`,
			LeviaLLMAnthropic, func(l LeviaLLMConfig) bool {
				return l.Kitt.URL == "https://kitt.glimps.lan" && l.Kitt.APIKey == "kk" && l.Kitt.API == "openai" && l.Kitt.NoCertCheck
			}},
		{"new format untouched", `{` + account + `,"llm":{"provider":"claude_subscription","claude_oauth_token":"sk-ant-oat01-x"}}`,
			LeviaLLMClaudeSubscription, func(l LeviaLLMConfig) bool { return l.ClaudeOAuthToken == "sk-ant-oat01-x" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config, err := BindAndValidateConfig(LeviaKey, json.RawMessage(tt.raw))
			if err != nil {
				t.Fatalf("BindAndValidateConfig() error = %v", err)
			}
			l := config.(*LeviaConfig).LLM
			if l.Provider != tt.provider || !tt.check(l) {
				t.Errorf("LLM = %+v, want provider %s", l, tt.provider)
			}
		})
	}
}

func TestLeviaConfig_MultiscriptsMovedIntoArtifactLab(t *testing.T) {
	var c LeviaConfig
	if err := json.Unmarshal([]byte(`{"tools":{"multiscripts":{"enabled":true,"url":"https://ms.example/v1/chat/completions","token":"t"}}}`), &c); err != nil {
		t.Fatal(err)
	}
	if ms := c.Tools.ArtifactLab.Multiscripts; !ms.Enabled || ms.Token != "t" {
		t.Errorf("tools.multiscripts not moved into tools.scriptlab.multiscripts: %+v", ms)
	}
}

func TestLeviaConfig_OpenCTI(t *testing.T) {
	gm := `"gmalware":{"connector_url":"http://gmalware:8000","token":"secret"}`
	raw := `{"tools":{` + gm + `,"opencti":{"url":"https://cti.example","public_url":"http://localhost:8080","token":"cti-token"}}}`
	config, err := BindAndValidateConfig(LeviaKey, json.RawMessage(raw))
	if err != nil {
		t.Fatalf("BindAndValidateConfig() error = %v", err)
	}
	c := config.(*LeviaConfig)
	o := c.Tools.OpenCTI
	if o.Enrichment != "validation" || o.Marking != "TLP:AMBER" || o.Author != "Levia (GLIMPS)" || len(o.PublishCodes) != 5 || o.Indicators {
		t.Errorf("OpenCTI defaults = %+v", o)
	}
	if o.PublicURL != "http://localhost:8080" {
		t.Errorf("OpenCTI public_url = %q", o.PublicURL)
	}
	bad := `{"tools":{` + gm + `,"opencti":{"url":"https://cti.example","public_url":"not a url"}}}`
	if _, err := BindAndValidateConfig(LeviaKey, json.RawMessage(bad)); err == nil {
		t.Error("an invalid OpenCTI public_url must be refused")
	}
	if c.Strip().(LeviaConfig).Tools.OpenCTI.Token != "" || c.Tools.OpenCTI.Token != "cti-token" {
		t.Error("Strip() must drop the OpenCTI token, and only in the copy")
	}
	for _, bad := range []string{`{"enrichment":"always"}`, `{"publish_codes":["DNL"]}`, `{"url":"not a url"}`} {
		raw := `{"tools":{` + gm + `,"opencti":` + bad + `}}`
		if _, err := BindAndValidateConfig(LeviaKey, json.RawMessage(raw)); err == nil {
			t.Errorf("BindAndValidateConfig(opencti %s) want error", bad)
		}
	}
	if !slices.Contains(events.ProposedActionType("").Values(), events.ProposedOpenCTIReport) {
		t.Error("opencti_report must be a valid proposed action type")
	}
}
