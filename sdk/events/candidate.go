package events

import (
	"context"
	"time"
)

// EventCandidateHandler is implemented by the handlers able to report a qualification candidate (GLIMPS Malware
// connector).
type EventCandidateHandler interface {
	NotifyCandidate(ctx context.Context, event CandidateEvent) (err error)
}

var (
	_ EventCandidateHandler = &Handler{}
	_ EventCandidateHandler = NoopEventHandler{}
)

// CandidateEvent reports a GLIMPS Malware analysis that a candidate search of the connector found: a false
// negative candidate (clean or suspicious analysis, search fn_search) or a false positive candidate (malicious
// analysis, search fp_search). Nothing was mitigated: the manager hands it to the agents for qualification.
// The connector reports each analysis once; the manager keys it by connector and element id.
type CandidateEvent struct {
	ElementID string               `json:"element_id" validate:"required,max=200" desc:"<instance>/<sid>: unique within the connector"`
	Instance  string               `json:"instance" validate:"required,max=32" desc:"name of the GLIMPS Malware instance, as in the connector config"`
	Search    QualificationTrigger `json:"search" validate:"required,oneof=fn_search fp_search" desc:"search that found the analysis: fn_search (false negative candidate) or fp_search (false positive candidate)"`
	Time      int64                `json:"time" desc:"unix timestamp, in seconds"`

	SID         string   `json:"sid" validate:"required" desc:"GLIMPS Malware analysis id"`
	SHA256      string   `json:"sha256" validate:"required,len=64,hexadecimal" desc:"sha256 of the submitted file"`
	Filename    string   `json:"filename,omitempty"`
	Score       int      `json:"score"`
	Malwares    []string `json:"malwares,omitempty"`
	Submitter   string   `json:"submitter,omitempty"`
	Tags        []string `json:"tags,omitempty" desc:"tags of the analysis in GLIMPS Malware"`
	SubmittedAt int64    `json:"submitted_at,omitempty" desc:"unix timestamp, in seconds"`
	AnalysisURL string   `json:"analysis_url,omitempty" desc:"link to the analysis in the GLIMPS Malware interface"`
}

// InitialVerdict is the GLIMPS Malware verdict the qualification starts from: malicious for a false positive
// candidate, not malicious for a false negative candidate.
func (e CandidateEvent) InitialVerdict() InitialVerdict {
	return InitialVerdict{Malicious: e.Search == TriggerFPSearch, Score: e.Score, Malwares: e.Malwares}
}

func (h *Handler) NotifyCandidate(ctx context.Context, event CandidateEvent) (err error) {
	if event.Time == 0 {
		event.Time = time.Now().Unix()
	}
	return h.notifier.Notify(ctx, event)
}

func (h NoopEventHandler) NotifyCandidate(ctx context.Context, event CandidateEvent) (err error) {
	return
}
