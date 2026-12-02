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
