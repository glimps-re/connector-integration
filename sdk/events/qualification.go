package events

import (
	"context"
	"encoding/json"
	"time"

	"github.com/glimps-re/connector-integration/sdk/validation"
)

// EventQualificationHandler is implemented by the handlers able to report the
// result of an agent qualification (connector kind "agent", e.g. Levia).
type EventQualificationHandler interface {
	NotifyQualification(ctx context.Context, event QualificationEvent) (err error)
}

var (
	_ EventQualificationHandler = &Handler{}
	_ EventQualificationHandler = NoopEventHandler{}
)

// QualificationEvent reports the state of a qualification (levée de doute). An
// agent sends it each time the qualification changes state; the manager keeps
// the latest one, keyed by ID. The sheet itself is opaque to the manager: only
// the fields it indexes or acts upon are typed.
type QualificationEvent struct {
	ID     string              `json:"id" validate:"required" desc:"qualification id, given by the qualify task"`
	Status QualificationStatus `json:"status" validate:"required,qualification_status"`
	Time   int64               `json:"time" desc:"unix timestamp, in seconds"`

	SourceConnectorID string               `json:"source_connector_id" desc:"connector that reported the mitigation (empty for a false negative candidate found in GLIMPS Malware)"`
	ElementID         string               `json:"element_id"`
	SHA256            string               `json:"sha256" validate:"required_without=ElementID" desc:"sha256 of the file carrying the verdict; empty for an email (the element id identifies it)"`
	SID               string               `json:"sid,omitempty" desc:"GLIMPS Malware analysis id"`
	Instance          string               `json:"instance,omitempty" validate:"max=32" desc:"GLIMPS Malware instance of the analysis (name in the config of the GLIMPS Malware connector); empty before the connector, or for an element of another connector"`
	Filename          string               `json:"filename,omitempty"`
	Trigger           QualificationTrigger `json:"trigger" validate:"required,qualification_trigger"`
	InitialVerdict    InitialVerdict       `json:"initial_verdict"`

	// Set once the qualification is concluded (status awaiting_validation or done)
	Category   QualificationCategory   `json:"category,omitempty" validate:"omitempty,qualification_category"`
	Confidence QualificationConfidence `json:"confidence,omitempty" validate:"omitempty,qualification_confidence"`
	Code       string                  `json:"code,omitempty" desc:"code of the Levia grid: VP-C, VP-P, FP-P, FN-P, DNL, RAS, RC"`
	Verdict    Verdict                 `json:"verdict,omitempty" validate:"omitempty,qualification_verdict" desc:"consolidated verdict of the element (malicious, suspicious, benign, undetermined); derived from the category when empty"`
	DecidedBy  DecidedBy               `json:"decided_by,omitempty" desc:"rule (no agent, no token) or agent"`
	Summary    string                  `json:"summary,omitempty" desc:"one-paragraph conclusion"`
	Sheet      json.RawMessage         `json:"sheet,omitempty" desc:"full qualification sheet (JSON, schema owned by the agent)"`
	Markdown   string                  `json:"markdown,omitempty" desc:"sheet rendered for reading"`
	ReusedFrom string                  `json:"reused_from,omitempty" desc:"qualification whose conclusion was reused (same carrier sha256)"`
	GroupKey   string                  `json:"group_key,omitempty" validate:"omitempty,max=128" desc:"elements of the same threat share it, to show and decide them together: sha256 of the carrier file, else of the element, else the element id"`

	ProposedActions []ProposedAction `json:"proposed_actions,omitempty" validate:"dive"`
	Executions      []Execution      `json:"executions,omitempty"`
	Error           string           `json:"error,omitempty" desc:"failure reason, for status failed"`
	Activity        string           `json:"activity,omitempty" desc:"what the agent is doing now, while running (e.g. 'agent : qualification · get_strings'); empty otherwise"`
}

// InitialVerdict is the GLIMPS Malware verdict before qualification.
type InitialVerdict struct {
	Malicious bool     `json:"malicious"`
	Score     int      `json:"score"`
	Malwares  []string `json:"malwares,omitempty"`
}

// ProposedAction is an action that results from a qualification. In validation
// mode it waits for an analyst decision (resolve-action task).
type ProposedAction struct {
	ID         string               `json:"id" validate:"required"`
	Type       ProposedActionType   `json:"type" validate:"required,proposed_action_type"`
	Target     string               `json:"target,omitempty"`
	Reason     string               `json:"reason,omitempty"`
	Expected   string               `json:"expected,omitempty"`
	Status     ProposedActionStatus `json:"status" validate:"required,proposed_action_status"`
	Autonomous bool                 `json:"autonomous" desc:"decided by the agent without analyst"`
	DecidedBy  string               `json:"decided_by,omitempty"`
	DecidedAt  int64                `json:"decided_at,omitempty" desc:"unix timestamp, in seconds"`
	Result     string               `json:"result,omitempty" desc:"where the action stands or how it ended, written by the agent (waiting, failure reason)"`
	Priority   ActionPriority       `json:"priority,omitempty" validate:"omitempty,oneof=required optional" desc:"required (default when empty): an analyst decision is expected before the case is closed; optional: further investigation offered on a concluded case"`
}

// ActionPriority tells whether a proposed action keeps the case open.
type ActionPriority string

const (
	// an analyst decision is expected: the qualification stays awaiting validation
	ActionPriorityRequired ActionPriority = "required"
	// further investigation offered on a case concluded with enough confidence: the qualification is done
	ActionPriorityOptional ActionPriority = "optional"
)

// Optional tells whether the action is only offered to go further.
func (a ProposedAction) Optional() bool {
	return a.Priority == ActionPriorityOptional
}

// Execution is one run of the agent on a qualification.
type Execution struct {
	SessionID           string             `json:"session_id"`
	Started             int64              `json:"started" desc:"unix timestamp, in seconds"`
	DurationMs          int64              `json:"duration_ms"`
	Turns               int                `json:"turns"`
	Models              []string           `json:"models"`
	InputTokens         int64              `json:"input_tokens"`
	OutputTokens        int64              `json:"output_tokens"`
	CacheReadTokens     int64              `json:"cache_read_tokens"`
	CacheCreationTokens int64              `json:"cache_creation_tokens"`
	CostUSD             float64            `json:"cost_usd"`
	CostByModel         map[string]float64 `json:"cost_by_model,omitempty"`
}

type QualificationStatus string

const (
	// created by the manager, qualify task sent
	QualificationPending QualificationStatus = "pending"
	// taken by the agent (triage or agent session running)
	QualificationRunning QualificationStatus = "running"
	// concluded, at least one proposed action waits for an analyst
	QualificationAwaitingValidation QualificationStatus = "awaiting_validation"
	// concluded, nothing left to decide
	QualificationDone QualificationStatus = "done"
	// timeout, cost limit or LLM error after retry
	QualificationFailed QualificationStatus = "failed"
)

func (QualificationStatus) Values() []QualificationStatus {
	return []QualificationStatus{QualificationPending, QualificationRunning, QualificationAwaitingValidation, QualificationDone, QualificationFailed}
}

// QualificationStatusTag is the validator tag validating a QualificationStatus.
const QualificationStatusTag = "qualification_status"

func (QualificationStatus) Validation() validation.EnumValidation {
	return validation.NewEnumValidation(QualificationStatus("").Values())
}

// QualificationCategory crosses the initial GLIMPS Malware verdict with the
// agent conclusion. "Ignored" means decided by rules, without agent nor token;
// "confirmed" means the agent ran and confirmed the verdict.
type QualificationCategory string

const (
	CategoryFPDetected    QualificationCategory = "fp_detected"
	CategoryFNDetected    QualificationCategory = "fn_detected"
	CategoryIndeterminate QualificationCategory = "indeterminate"
	CategoryTPConfirmed   QualificationCategory = "tp_confirmed"
	CategoryTNConfirmed   QualificationCategory = "tn_confirmed"
	CategoryTPIgnored     QualificationCategory = "tp_ignored"
	CategoryTNIgnored     QualificationCategory = "tn_ignored"
	// the verdict comes from a YARA rule written by the client: neither FP nor TP for GLIMPS
	CategoryClientRule QualificationCategory = "client_rule"
	CategoryFailed     QualificationCategory = "failed"
)

func (QualificationCategory) Values() []QualificationCategory {
	return []QualificationCategory{
		CategoryFPDetected, CategoryFNDetected, CategoryIndeterminate,
		CategoryTPConfirmed, CategoryTNConfirmed, CategoryTPIgnored, CategoryTNIgnored,
		CategoryClientRule, CategoryFailed,
	}
}

// QualificationCategoryTag is the validator tag validating a QualificationCategory.
const QualificationCategoryTag = "qualification_category"

func (QualificationCategory) Validation() validation.EnumValidation {
	return validation.NewEnumValidation(QualificationCategory("").Values())
}

// Verdict is what the element is (a file today; an email, a log line or any other threat later), as opposed to the
// category, which tells whether the detection was right. It changes along the qualification: initial verdict of the
// detection, conclusion of the agent, deepening, analyst.
type Verdict string

const (
	VerdictMalicious    Verdict = "malicious"
	VerdictSuspicious   Verdict = "suspicious"
	VerdictBenign       Verdict = "benign"
	VerdictUndetermined Verdict = "undetermined"
)

func (Verdict) Values() []Verdict {
	return []Verdict{VerdictMalicious, VerdictSuspicious, VerdictBenign, VerdictUndetermined}
}

// VerdictTag is the validator tag validating a Verdict.
const VerdictTag = "qualification_verdict"

func (Verdict) Validation() validation.EnumValidation {
	return validation.NewEnumValidation(Verdict("").Values())
}

// SuspiciousScore is the detection score from which an element not flagged malicious is suspicious.
const SuspiciousScore = 100

// Verdict of the detection before qualification.
func (v InitialVerdict) Verdict() Verdict {
	switch {
	case v.Malicious:
		return VerdictMalicious
	case v.Score >= SuspiciousScore:
		return VerdictSuspicious
	default:
		return VerdictBenign
	}
}

// VerdictOf is the verdict a category implies; empty for a failed or unknown category. A client rule means the
// client considers the element malicious.
func VerdictOf(c QualificationCategory) Verdict {
	switch c {
	case CategoryTPConfirmed, CategoryTPIgnored, CategoryFNDetected, CategoryClientRule:
		return VerdictMalicious
	case CategoryFPDetected, CategoryTNConfirmed, CategoryTNIgnored:
		return VerdictBenign
	case CategoryIndeterminate:
		return VerdictUndetermined
	default:
		return ""
	}
}

type QualificationConfidence string

const (
	ConfidenceHigh   QualificationConfidence = "high"
	ConfidenceMedium QualificationConfidence = "medium"
	ConfidenceLow    QualificationConfidence = "low"
)

func (QualificationConfidence) Values() []QualificationConfidence {
	return []QualificationConfidence{ConfidenceHigh, ConfidenceMedium, ConfidenceLow}
}

// QualificationConfidenceTag is the validator tag validating a QualificationConfidence.
const QualificationConfidenceTag = "qualification_confidence"

func (QualificationConfidence) Validation() validation.EnumValidation {
	return validation.NewEnumValidation(QualificationConfidence("").Values())
}

type QualificationTrigger string

const (
	// an analyst clicked "Lever le doute"
	TriggerManual QualificationTrigger = "manual"
	// the manager pushed the qualify task on a mitigation received (autonomous trigger)
	TriggerAutonomous QualificationTrigger = "autonomous"
	// a false negative candidate found by a candidate search in GLIMPS Malware (no mitigation behind)
	TriggerFNSearch QualificationTrigger = "fn_search"
	// a false positive candidate found by a candidate search in GLIMPS Malware (no mitigation behind)
	TriggerFPSearch QualificationTrigger = "fp_search"
)

func (QualificationTrigger) Values() []QualificationTrigger {
	return []QualificationTrigger{TriggerManual, TriggerAutonomous, TriggerFNSearch, TriggerFPSearch}
}

// QualificationTriggerTag is the validator tag validating a QualificationTrigger.
const QualificationTriggerTag = "qualification_trigger"

func (QualificationTrigger) Validation() validation.EnumValidation {
	return validation.NewEnumValidation(QualificationTrigger("").Values())
}

type DecidedBy string

const (
	DecidedByRule  DecidedBy = "rule"
	DecidedByAgent DecidedBy = "agent"
	// the verdict was corrected by an analyst
	DecidedByAnalyst DecidedBy = "analyst"
)

type ProposedActionType string

const (
	// restore the quarantined element: the manager sends a restore task to the source connector
	ProposedRestore ProposedActionType = "restore"
	// report the false positive / false negative to GLIMPS
	ProposedReportFP ProposedActionType = "report_false_positive"
	ProposedReportFN ProposedActionType = "report_false_negative"
	// quarantine a false negative, when the source connector allows it
	ProposedQuarantine ProposedActionType = "quarantine"
	// hand the case over to an analyst
	ProposedEscalate ProposedActionType = "escalate"
	// tell the client its own rule caught the element
	ProposedInformClient ProposedActionType = "inform_client"
	// deepening (approfondissement), run by the agent once approved:
	// re-submit the sample for a dynamic analysis
	ProposedResubmitDynamic ProposedActionType = "resubmit_dynamic"
	// compute the capa capabilities of an executable
	ProposedRequestCapa ProposedActionType = "request_capa"
	// targeted reverse engineering of the functions flagged by the engines
	ProposedReverse ProposedActionType = "reverse"
	// open web search of a hash, IOC or string; the target lists the exact queries ("<kind>: <query>" per line)
	ProposedOpenSearch ProposedActionType = "open_search"
	// call of a tool of an MCP server of the client; the target is "<server>.<tool> <JSON arguments>"
	ProposedCustomTool ProposedActionType = "custom_tool"
	// interactive sandbox of GLIMPS Malware, run by the analyst (the target is the link to the analysis); once the
	// analyst marks it done (approve, observations in the comment), the agent requalifies
	ProposedInteractiveSandbox ProposedActionType = "interactive_sandbox"
	// read the body of an email (personal data): the agent qualifies from headers, links and rules otherwise
	ProposedReadEmailBody ProposedActionType = "read_email_body"
	// publish the sheet as a report in the OpenCTI of Levia (written by Levia, not the agent)
	ProposedOpenCTIReport ProposedActionType = "opencti_report"
)

func (ProposedActionType) Values() []ProposedActionType {
	return []ProposedActionType{
		ProposedRestore, ProposedReportFP, ProposedReportFN, ProposedQuarantine,
		ProposedEscalate, ProposedInformClient, ProposedResubmitDynamic, ProposedRequestCapa, ProposedReverse,
		ProposedOpenSearch, ProposedCustomTool, ProposedInteractiveSandbox, ProposedReadEmailBody, ProposedOpenCTIReport,
	}
}

// ProposedActionTypeTag is the validator tag validating a ProposedActionType.
const ProposedActionTypeTag = "proposed_action_type"

func (ProposedActionType) Validation() validation.EnumValidation {
	return validation.NewEnumValidation(ProposedActionType("").Values())
}

type ProposedActionStatus string

const (
	ActionStatusProposed ProposedActionStatus = "proposed"
	ActionStatusApproved ProposedActionStatus = "approved"
	ActionStatusRejected ProposedActionStatus = "rejected"
	ActionStatusExecuted ProposedActionStatus = "executed"
	ActionStatusFailed   ProposedActionStatus = "failed"
	// a deepening action the agent is running now
	ActionStatusRunning ProposedActionStatus = "running"
)

func (ProposedActionStatus) Values() []ProposedActionStatus {
	return []ProposedActionStatus{ActionStatusProposed, ActionStatusApproved, ActionStatusRejected, ActionStatusExecuted, ActionStatusFailed, ActionStatusRunning}
}

// ProposedActionStatusTag is the validator tag validating a ProposedActionStatus.
const ProposedActionStatusTag = "proposed_action_status"

func (ProposedActionStatus) Validation() validation.EnumValidation {
	return validation.NewEnumValidation(ProposedActionStatus("").Values())
}

func (h *Handler) NotifyQualification(ctx context.Context, event QualificationEvent) (err error) {
	if event.Time == 0 {
		event.Time = time.Now().Unix()
	}
	return h.notifier.Notify(ctx, event)
}

func (h NoopEventHandler) NotifyQualification(ctx context.Context, event QualificationEvent) (err error) {
	return
}
