package events

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/glimps-re/connector-integration/sdk/metrics"
)

func TestHandler_NotifyQualification(t *testing.T) {
	t.Run("sets time and forwards the event", func(t *testing.T) {
		var got any
		h := NewHandler(notifierMock{notifyMock: func(ctx context.Context, event any) (err error) {
			got = event
			return
		}}, nil, nil, &metrics.MetricsCollector{})
		before := time.Now().Unix()
		err := h.NotifyQualification(t.Context(), QualificationEvent{ID: "q1", Status: QualificationRunning})
		if err != nil {
			t.Fatalf("NotifyQualification() error = %v", err)
		}
		ev, ok := got.(QualificationEvent)
		if !ok {
			t.Fatalf("notified event type = %T, want QualificationEvent", got)
		}
		if ev.ID != "q1" || ev.Time < before {
			t.Errorf("notified event = %+v, want id q1 and time set", ev)
		}
	})
	t.Run("keeps given time", func(t *testing.T) {
		var got QualificationEvent
		h := NewHandler(notifierMock{notifyMock: func(ctx context.Context, event any) (err error) {
			got, _ = event.(QualificationEvent)
			return
		}}, nil, nil, &metrics.MetricsCollector{})
		if err := h.NotifyQualification(t.Context(), QualificationEvent{ID: "q1", Time: 42}); err != nil {
			t.Fatalf("NotifyQualification() error = %v", err)
		}
		if got.Time != 42 {
			t.Errorf("time = %d, want 42", got.Time)
		}
	})
	t.Run("error", func(t *testing.T) {
		h := NewHandler(notifierMock{notifyMock: func(ctx context.Context, event any) (err error) {
			return errors.New("test want error")
		}}, nil, nil, &metrics.MetricsCollector{})
		if err := h.NotifyQualification(t.Context(), QualificationEvent{ID: "q1"}); err == nil {
			t.Error("NotifyQualification() want error")
		}
	})
}

func TestVerdicts(t *testing.T) {
	initial := []struct {
		v    InitialVerdict
		want Verdict
	}{
		{InitialVerdict{Malicious: true, Score: 50}, VerdictMalicious},
		{InitialVerdict{Score: SuspiciousScore}, VerdictSuspicious},
		{InitialVerdict{Score: 99}, VerdictBenign},
	}
	for _, tc := range initial {
		if got := tc.v.Verdict(); got != tc.want {
			t.Errorf("%+v.Verdict() = %q, want %q", tc.v, got, tc.want)
		}
	}
	byCategory := map[QualificationCategory]Verdict{
		CategoryTPConfirmed:   VerdictMalicious,
		CategoryFNDetected:    VerdictMalicious,
		CategoryClientRule:    VerdictMalicious,
		CategoryFPDetected:    VerdictBenign,
		CategoryTNIgnored:     VerdictBenign,
		CategoryIndeterminate: VerdictUndetermined,
		CategoryFailed:        "",
	}
	for c, want := range byCategory {
		if got := VerdictOf(c); got != want {
			t.Errorf("VerdictOf(%q) = %q, want %q", c, got, want)
		}
	}
	for _, c := range QualificationCategory("").Values() {
		if v := VerdictOf(c); v != "" && !slices.Contains(Verdict("").Validation().Allowed, string(v)) {
			t.Errorf("VerdictOf(%q) = %q is not a valid verdict", c, v)
		}
	}
}
