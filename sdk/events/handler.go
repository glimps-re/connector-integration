package events

import (
	"context"
	"log/slog"
	"sync"

	"github.com/glimps-re/connector-integration/sdk/metrics"
	"github.com/glimps-re/connector-integration/sdk/validation"
)

type EventHandler interface {
	EventLogHandler
	EventErrorHandler
	EventMitigationHandler
}

var _ EventHandler = &Handler{}

type Event interface {
	MitigationEvent | TaskEvent | LogEvent | ErrorEvent | ResolutionEvent | QualificationEvent | ChatEvent | ToolsCheckEvent | SkillsEvent | CandidateEvent
}

type EventType string

const (
	TaskAck    EventType = "task"
	Mitigation EventType = "mitigation"
	Log        EventType = "log"
	Error      EventType = "error"
	Resolution EventType = "resolution"
	// sent by agents (connector kind "agent")
	Qualification EventType = "qualification"
	Chat          EventType = "chat"
	ToolsCheck    EventType = "tools_check"
	Skills        EventType = "skills"
	// sent by the GLIMPS Malware connector
	Candidate EventType = "candidate"
)

func (EventType) Values() []EventType {
	return []EventType{TaskAck, Mitigation, Log, Error, Resolution, Qualification, Chat, ToolsCheck, Skills, Candidate}
}

// EventTypeTag is the validator tag validating an EventType.
const EventTypeTag = "event_type"

func (EventType) Validation() validation.EnumValidation {
	return validation.NewEnumValidation(EventType("").Values())
}

type Notifier interface {
	// event MUST be an `Event``
	Notify(ctx context.Context, event any) (err error)
}

type Handler struct {
	logHandler       slog.Handler
	notifier         Notifier
	errors           map[ErrorEventType]string
	metricsCollector *metrics.MetricsCollector
	lock             sync.Mutex
}

func NewHandler(notifier Notifier, logLeveler slog.Leveler, unresolvedError map[ErrorEventType]string, metricsCollector *metrics.MetricsCollector) (h *Handler) {
	if unresolvedError == nil {
		unresolvedError = make(map[ErrorEventType]string)
	}
	return &Handler{
		logHandler: &LogHandler{
			eventPusher: notifier,
			leveler:     logLeveler,
		},
		notifier:         notifier,
		errors:           unresolvedError,
		metricsCollector: metricsCollector,
	}
}
