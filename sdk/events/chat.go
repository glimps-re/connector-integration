package events

import (
	"context"
	"time"

	"github.com/glimps-re/connector-integration/sdk/validation"
)

// ChatEvent is the reply of an agent to a chat message of the console. An agent may send several events for
// the same MessageID (thinking, then done or error); the manager keeps the latest.
type ChatEvent struct {
	ConversationID string     `json:"conversation_id" validate:"required"`
	MessageID      string     `json:"message_id" validate:"required" desc:"id of the reply, given by the chat task"`
	Status         ChatStatus `json:"status" validate:"required,chat_status"`
	Text           string     `json:"text,omitempty" desc:"reply, in Markdown"`
	CostUSD        float64    `json:"cost_usd,omitempty"`
	Error          string     `json:"error,omitempty"`
	Time           int64      `json:"time" desc:"unix timestamp, in seconds"`
	// actions the agent proposes; an analyst executes them from the console, the agent never does
	Actions []ChatAction `json:"actions,omitempty" validate:"dive"`
}

// ChatAction is an action proposed by the agent in a chat reply. The console shows it as a card that an
// analyst confirms; the manager then executes it with the existing mechanisms, in the analyst's name.
type ChatAction struct {
	ID     string            `json:"id" validate:"required"`
	Type   ChatActionType    `json:"type" validate:"required,chat_action_type"`
	Label  string            `json:"label" validate:"required" desc:"what the analyst confirms, e.g. Restore invoice.js (host)"`
	Reason string            `json:"reason,omitempty"`
	Params map[string]string `json:"params" desc:"connector_id, element_id, qualification_id, action_id, deepen_type, target, question, category, confidence, comment"`
}

type ChatActionType string

const (
	// release a quarantined element (restore task to its connector)
	ChatRestore ChatActionType = "restore"
	// qualify a mitigation
	ChatQualify ChatActionType = "qualify"
	// qualify again
	ChatRetry ChatActionType = "retry"
	// deepening: reverse, capa, dynamic analysis
	ChatDeepen ChatActionType = "deepen"
	// decide an action proposed in a qualification
	ChatApproveAction ChatActionType = "approve_action"
	ChatRejectAction  ChatActionType = "reject_action"
	// analyst correction of a verdict (category, confidence)
	ChatOverrideVerdict ChatActionType = "override_verdict"
)

func (ChatActionType) Values() []ChatActionType {
	return []ChatActionType{ChatRestore, ChatQualify, ChatRetry, ChatDeepen, ChatApproveAction, ChatRejectAction, ChatOverrideVerdict}
}

// ChatActionTypeTag is the validator tag validating a ChatActionType.
const ChatActionTypeTag = "chat_action_type"

func (ChatActionType) Validation() validation.EnumValidation {
	return validation.NewEnumValidation(ChatActionType("").Values())
}

type ChatStatus string

const (
	ChatThinking ChatStatus = "thinking"
	ChatDone     ChatStatus = "done"
	ChatError    ChatStatus = "error"
)

func (ChatStatus) Values() []ChatStatus {
	return []ChatStatus{ChatThinking, ChatDone, ChatError}
}

// ChatStatusTag is the validator tag validating a ChatStatus.
const ChatStatusTag = "chat_status"

func (ChatStatus) Validation() validation.EnumValidation {
	return validation.NewEnumValidation(ChatStatus("").Values())
}

// EventChatHandler is implemented by the handlers able to send chat replies (agents).
type EventChatHandler interface {
	NotifyChat(ctx context.Context, event ChatEvent) (err error)
}

var (
	_ EventChatHandler = &Handler{}
	_ EventChatHandler = NoopEventHandler{}
)

func (h *Handler) NotifyChat(ctx context.Context, event ChatEvent) (err error) {
	if event.Time == 0 {
		event.Time = time.Now().Unix()
	}
	return h.notifier.Notify(ctx, event)
}

func (h NoopEventHandler) NotifyChat(ctx context.Context, event ChatEvent) (err error) {
	return
}
