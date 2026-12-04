package sdk

import (
	"encoding/json"

	"github.com/glimps-re/connector-integration/sdk/events"
	"github.com/glimps-re/connector-integration/sdk/validation"
)

type Task struct {
	ID           string          `json:"id"`
	ConnectorID  string          `json:"connector_id"`
	Action       ActionType      `json:"action"`
	Created      int64           `json:"created" desc:"unix timestamp, in seconds"`
	Started      int64           `json:"started" desc:"unix timestamp, in seconds"`
	Completed    int64           `json:"completed" desc:"unix timestamp, in seconds"`
	Archived     bool            `json:"archived"`
	Error        bool            `json:"error"`
	ErrorMessage string          `json:"error_message"`
	OriginalID   string          `json:"original_id"`
	Content      json.RawMessage `json:"content,omitempty"`
}

type ActionType string

const (
	ActionUpdateConfig ActionType = "update-config"
	ActionStop         ActionType = "stop"
	ActionStart        ActionType = "start"
	ActionRestore      ActionType = "restore"
	// Agent actions (connector kind "agent")
	ActionQualify       ActionType = "qualify"
	ActionResolveAction ActionType = "resolve-action"
	// an analyst asks for a deepening (reverse, capa, dynamic analysis) the agent did not propose
	ActionDeepen ActionType = "deepen"
	// a chat message of the console to answer (event chat)
	ActionChat ActionType = "chat"
	// check that every tool of the agent is reachable and accepts its credentials (event tools_check)
	ActionCheckTools ActionType = "check-tools"
)

func (ActionType) Values() []ActionType {
	return []ActionType{ActionUpdateConfig, ActionStop, ActionStart, ActionRestore, ActionQualify, ActionResolveAction, ActionDeepen, ActionChat, ActionCheckTools}
}

// TaskActionTag is the validator tag validating an ActionType.
const TaskActionTag = "task_action"

func (ActionType) Validation() validation.EnumValidation {
	return validation.NewEnumValidation(ActionType("").Values())
}

type RestoreActionContent struct {
	ID string `json:"id" desc:"required"`
}

// QualifyActionContent asks an agent to qualify (lever le doute sur) an element
// mitigated by a source connector. The manager creates the qualification
// (status pending) before sending the task; the agent reports on it with
// QualificationEvent under the same QualificationID.
type QualifyActionContent struct {
	QualificationID   string                      `json:"qualification_id" validate:"required" desc:"required, created by the manager"`
	SourceConnectorID string                      `json:"source_connector_id" validate:"required_without=SID" desc:"connector that reported the mitigation; empty for a false negative candidate (SID required then)"`
	ElementID         string                      `json:"element_id" validate:"required_without=SID" desc:"mitigated element (as in the mitigation event); empty for a false negative candidate"`
	InfoType          events.MitigationInfoType   `json:"info_type" validate:"omitempty,mitigation_infotype"`
	Reason            events.MitigationReason     `json:"reason" validate:"omitempty,mitigation_reason"`
	MitigationAction  events.MitigationAction     `json:"mitigation_action" validate:"omitempty,mitigation_action"`
	SHA256            string                      `json:"sha256" validate:"required_unless=InfoType email" desc:"sha256 of the file carrying the verdict; empty for an email mitigation"`
	SID               string                      `json:"sid,omitempty" desc:"optional, GLIMPS Malware analysis id when known"`
	GMalwareURLs      []string                    `json:"gmalware_urls,omitempty"`
	Malwares          []string                    `json:"malwares,omitempty"`
	Filename          string                      `json:"filename,omitempty"`
	Trigger           events.QualificationTrigger `json:"trigger" validate:"required,qualification_trigger"`
	RequestedBy       string                      `json:"requested_by,omitempty" desc:"user who clicked, for a manual trigger"`
}

// ResolveActionContent forwards an analyst decision on an action proposed by an
// agent. When the decision approves a restore, the manager itself sends the
// restore task to the source connector: an agent never drives other connectors.
type ResolveActionContent struct {
	QualificationID string   `json:"qualification_id" validate:"required"`
	ActionID        string   `json:"action_id" validate:"required"`
	Decision        Decision `json:"decision" validate:"required,decision"`
	Author          string   `json:"author"`
	Comment         string   `json:"comment,omitempty"`
}

// DeepenActionContent asks an agent to run a deepening action on a concluded qualification, approved by the
// analyst who requested it. The manager has already added the action (status approved) to the qualification.
type DeepenActionContent struct {
	QualificationID string                    `json:"qualification_id" validate:"required"`
	ActionID        string                    `json:"action_id" validate:"required"`
	Type            events.ProposedActionType `json:"type" validate:"required,oneof=resubmit_dynamic request_capa reverse open_search"`
	Target          string                    `json:"target,omitempty" desc:"e.g. function addresses, file of the tree"`
	Reason          string                    `json:"reason,omitempty" desc:"the question the deepening must answer"`
	Author          string                    `json:"author"`
}

// ChatActionContent is a chat message of the console for an agent. History carries the previous turns of the
// conversation (oldest first), so that the agent needs no state of its own.
type ChatActionContent struct {
	ConversationID string     `json:"conversation_id" validate:"required"`
	MessageID      string     `json:"message_id" validate:"required" desc:"id the reply must carry"`
	Text           string     `json:"text" validate:"required,max=4000"`
	Author         string     `json:"author"`
	History        []ChatTurn `json:"history,omitempty"`
}

// CheckToolsActionContent asks an agent to check its tools (button of the console); the agent reports with
// events.ToolsCheckEvent under the same CheckID. The check runs with the stored configuration.
type CheckToolsActionContent struct {
	CheckID     string `json:"check_id" validate:"required"`
	RequestedBy string `json:"requested_by,omitempty" desc:"user who clicked"`
}

type ChatTurn struct {
	Role string `json:"role" validate:"oneof=user assistant"`
	Text string `json:"text"`
}

type Decision string

const (
	DecisionApproved Decision = "approved"
	DecisionRejected Decision = "rejected"
)

func (Decision) Values() []Decision {
	return []Decision{DecisionApproved, DecisionRejected}
}

// DecisionTag is the validator tag validating a Decision.
const DecisionTag = "decision"

func (Decision) Validation() validation.EnumValidation {
	return validation.NewEnumValidation(Decision("").Values())
}

type TaskStatus string

const (
	StatusCancelled TaskStatus = "cancelled"
	StatusPending   TaskStatus = "pending"
	StatusToAck     TaskStatus = "toack"
	StatusError     TaskStatus = "error"
	StatusArchived  TaskStatus = "archived"
	StatusUnknown   TaskStatus = "unknown"
)

func (TaskStatus) Values() []TaskStatus {
	return []TaskStatus{StatusCancelled, StatusPending, StatusToAck, StatusError, StatusArchived, StatusUnknown}
}

// FilterableValues lists the statuses usable as a search filter. 'unknown' is
// excluded: it is a fallback in Status() and has no corresponding search filter.
func (TaskStatus) FilterableValues() []TaskStatus {
	return []TaskStatus{StatusCancelled, StatusPending, StatusToAck, StatusError, StatusArchived}
}

// TaskStatusTag is the validator tag validating a TaskStatus search filter.
const TaskStatusTag = "task_status"

func (TaskStatus) Validation() validation.EnumValidation {
	return validation.NewEnumValidation(TaskStatus("").FilterableValues())
}

func (t Task) Status() string {
	switch {
	case t.Started == 0 && t.Archived:
		return string(StatusCancelled)
	case t.Started == 0:
		return string(StatusPending)
	case t.Started > 0 && t.Completed == 0:
		return string(StatusToAck)
	case t.Error && !t.Archived:
		return string(StatusError)
	case t.Archived:
		return string(StatusArchived)
	default:
		return string(StatusUnknown)
	}
}
