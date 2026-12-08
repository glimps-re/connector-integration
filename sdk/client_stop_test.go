package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/glimps-re/connector-integration/sdk/events"
	"github.com/glimps-re/connector-integration/sdk/metrics"
)

// fakeConsole serves one queued task per poll, then holds the poll open, and
// records the task acknowledgements.
type fakeConsole struct {
	mu      sync.Mutex
	queue   []Task
	polls   int
	acks    map[string]string
	hangAck chan struct{}
}

func (f *fakeConsole) handler(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == basePath+"/tasks":
		// The server only notices a closed connection once the body is read.
		_, _ = io.Copy(io.Discard, r.Body)
		f.mu.Lock()
		f.polls++
		var out []Task
		if len(f.queue) > 0 {
			out = f.queue[:1]
			f.queue = f.queue[1:]
		}
		f.mu.Unlock()
		if out == nil {
			<-r.Context().Done()
			return
		}
		_ = json.NewEncoder(w).Encode(getTasksResp{Tasks: out})
	case r.Method == http.MethodPost && r.URL.Path == basePath+"/events":
		req := new(postEventRequest)
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(req); err != nil || req.EventType != events.TaskAck {
			w.WriteHeader(http.StatusOK)
			return
		}
		if f.hangAck != nil {
			select {
			case <-f.hangAck:
			case <-r.Context().Done():
			}
			return
		}
		ev := new(events.TaskEvent)
		if err := json.Unmarshal(req.Event, ev); err == nil {
			f.mu.Lock()
			f.acks[ev.TaskID] = ev.Error
			f.mu.Unlock()
		}
		w.WriteHeader(http.StatusOK)
	default:
		w.WriteHeader(http.StatusOK)
	}
}

func (f *fakeConsole) ackOf(id string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.acks[id]
	return e, ok
}

func (f *fakeConsole) pollCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.polls
}

// blockingConnector blocks in Restore until released.
type blockingConnector struct {
	entered chan struct{}
	release chan struct{}
}

func (b *blockingConnector) Start(context.Context) error                      { return nil }
func (b *blockingConnector) Stop(context.Context) error                       { return nil }
func (b *blockingConnector) Configure(context.Context, json.RawMessage) error { return nil }
func (b *blockingConnector) Status() ConnectorStatus                          { return Started }
func (b *blockingConnector) Restore(context.Context, RestoreActionContent) error {
	close(b.entered)
	<-b.release
	return nil
}

func newTestClient(srv *httptest.Server) ConnectorManagerClient {
	return ConnectorManagerClient{
		httpClient:       srv.Client(),
		url:              srv.URL,
		apiKey:           "key",
		metricsCollector: &metrics.MetricsCollector{},
		auth:             &authState{},
	}
}

// buffered returns a task that runs, then n tasks that wait in the buffer.
func buffered(n int) []Task {
	tasks := make([]Task, 0, n+1)
	tasks = append(tasks, restoreTask("run"))
	for i := range n {
		tasks = append(tasks, restoreTask(fmt.Sprintf("buf%d", i)))
	}
	return tasks
}

func restoreTask(id string) Task {
	return Task{ID: id, Action: ActionRestore, Content: json.RawMessage(`{"id":"q1"}`)}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStart_StopAcksBufferedTasksWithAnError(t *testing.T) {
	setPollFloor(t, 0)

	f := &fakeConsole{
		queue: []Task{restoreTask("run"), restoreTask("buf1"), restoreTask("buf2")},
		acks:  map[string]string{},
	}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	defer srv.Close()
	conn := &blockingConnector{entered: make(chan struct{}), release: make(chan struct{})}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		newTestClient(srv).Start(ctx, conn)
	}()

	<-conn.entered
	// The polling goroutine keeps fetching while the first task runs: both
	// others end up buffered (served) and a fourth poll is held open.
	eventually(t, "the buffered tasks to be fetched", func() bool { return f.pollCount() >= 4 })
	cancel()
	close(conn.release)

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Start did not return after the stop")
	}

	if e, ok := f.ackOf("run"); !ok || e != "" {
		t.Errorf("task that ran: ack = (%q, %v), want an ack without error", e, ok)
	}
	for _, id := range []string{"buf1", "buf2"} {
		if e, ok := f.ackOf(id); !ok || e != stoppedTaskError {
			t.Errorf("task %s: ack = (%q, %v), want %q", id, e, ok, stoppedTaskError)
		}
	}
}

func TestStart_StopStaysBoundedWhenConsoleDoesNotAnswer(t *testing.T) {
	setPollFloor(t, 0)

	setAckTimeout(t, 500*time.Millisecond)

	f := &fakeConsole{
		queue:   buffered(9),
		acks:    map[string]string{},
		hangAck: make(chan struct{}),
	}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	defer srv.Close()
	defer close(f.hangAck)
	conn := &blockingConnector{entered: make(chan struct{}), release: make(chan struct{})}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		newTestClient(srv).Start(ctx, conn)
	}()

	<-conn.entered
	eventually(t, "the buffered tasks to be fetched", func() bool { return f.pollCount() >= 11 })
	cancel()
	close(conn.release)
	stopped := time.Now()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Start did not return although the console does not answer")
	}
	// One ackTimeout for the task that ran and one for the whole drain; a
	// timeout per buffered task would take 9 times more.
	if took := time.Since(stopped); took > 4*ackTimeout {
		t.Errorf("stop took %s, want less than %s", took, 4*ackTimeout)
	}
}

func TestFailBufferedTasks_acksEveryTaskAsStoppedWithoutRunningAny(t *testing.T) {
	f := &fakeConsole{acks: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tasks := make(chan Task, 3)
	for _, id := range []string{"b1", "b2", "b3"} {
		tasks <- restoreTask(id)
	}
	close(tasks)
	first := restoreTask("first")

	newTestClient(srv).failBufferedTasks(ctx, &first, tasks)

	for _, id := range []string{"first", "b1", "b2", "b3"} {
		if e, ok := f.ackOf(id); !ok || e != stoppedTaskError {
			t.Errorf("task %s: ack = (%q, %v), want %q", id, e, ok, stoppedTaskError)
		}
	}
}

func TestStart_ContextCancelledBeforeStartFetchesAndRunsNothing(t *testing.T) {
	f := &fakeConsole{queue: buffered(3), acks: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	defer srv.Close()
	conn := &blockingConnector{entered: make(chan struct{}), release: make(chan struct{})}
	close(conn.release)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		newTestClient(srv).Start(ctx, conn)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Start did not return with a cancelled context")
	}
	select {
	case <-conn.entered:
		t.Error("a task ran although the context was cancelled before Start")
	default:
	}
	if n := f.pollCount(); n != 0 {
		t.Errorf("%d polls although the context was cancelled before Start", n)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.acks) != 0 {
		t.Errorf("acks = %v, want none: nothing was fetched", f.acks)
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func setAckTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	prev := ackTimeout
	ackTimeout = d
	t.Cleanup(func() { ackTimeout = prev })
}

// captureLogger replaces the package logger for the test: not for parallel tests.
func captureLogger(t *testing.T) *syncBuffer {
	t.Helper()
	out := new(syncBuffer)
	prev := logger
	logger = slog.New(slog.NewJSONHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug})).WithGroup("connectors-manager-client")
	t.Cleanup(func() { logger = prev })
	return out
}

// logRecord is one line of the captured JSON log: the attributes of the
// package logger sit in its group.
type logRecord struct {
	Level, Msg string
	Group      struct {
		TaskID  string   `json:"task-id"`
		TaskIDs []string `json:"task-ids"`
		Cause   string   `json:"cause"`
		Kind    string   `json:"kind"`
		Error   string   `json:"error"`
	} `json:"connectors-manager-client"`
	Raw string `json:"-"`
}

func logRecords(t *testing.T, raw string) []logRecord {
	t.Helper()
	var out []logRecord
	for line := range strings.SplitSeq(strings.TrimSpace(raw), "\n") {
		if line == "" {
			continue
		}
		var rec logRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		rec.Raw = line
		out = append(out, rec)
	}
	return out
}

func leftWarnings(t *testing.T, raw string) []logRecord {
	t.Helper()
	var out []logRecord
	for _, rec := range logRecords(t, raw) {
		if rec.Msg == "tasks left unacknowledged at the stop" {
			if rec.Level != "WARN" {
				t.Errorf("level = %s, want WARN", rec.Level)
			}
			out = append(out, rec)
		}
	}
	return out
}

// ackServer answers the nth acknowledgement (from 0) with handle and counts them.
func ackServer(t *testing.T, handle func(n int, w http.ResponseWriter, r *http.Request)) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var acks atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
		handle(int(acks.Add(1))-1, w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &acks
}

func closedTasks(ids ...string) chan Task {
	tasks := make(chan Task, len(ids))
	for _, id := range ids {
		tasks <- restoreTask(id)
	}
	close(tasks)
	return tasks
}

func TestFailBufferedTasks_logsCauseOfTheFirstFailedAck(t *testing.T) {
	setAckTimeout(t, 300*time.Millisecond)
	out := captureLogger(t)
	srv, _ := ackServer(t, func(n int, w http.ResponseWriter, r *http.Request) {
		switch n {
		case 0:
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("first-failure-body"))
		case 1:
			<-r.Context().Done()
		default:
			w.WriteHeader(http.StatusOK)
		}
	})
	first := restoreTask("first")

	newTestClient(srv).failBufferedTasks(context.Background(), &first, closedTasks("b1", "b2"))

	got := leftWarnings(t, out.String())
	if len(got) != 1 {
		t.Fatalf("%d warnings, want 1:\n%s", len(got), out.String())
	}
	w := got[0]
	if !slices.Equal(w.Group.TaskIDs, []string{"first", "b1", "b2"}) {
		t.Errorf("task-ids = %v, want [first b1 b2]", w.Group.TaskIDs)
	}
	if !strings.Contains(w.Group.Cause, "503") || !strings.Contains(w.Group.Cause, "first-failure-body") {
		t.Errorf("cause = %q, want the first failure (503, first-failure-body)", w.Group.Cause)
	}
	if w.Group.Kind != "http status 503" {
		t.Errorf("kind = %q, want %q", w.Group.Kind, "http status 503")
	}
}

func TestFailBufferedTasks_logsDeadlineWhenNoAckFailed(t *testing.T) {
	setAckTimeout(t, 0)
	out := captureLogger(t)
	srv, _ := ackServer(t, func(_ int, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

	// With the budget already over, the loop picks at random between the
	// deadline and a ready task: run up to 60 times, until the deadline is
	// picked first so that no ack failed.
	var bare *logRecord
	for range 60 {
		newTestClient(srv).failBufferedTasks(context.Background(), nil, closedTasks("b1", "b2", "b3"))
		for _, w := range leftWarnings(t, out.String()) {
			if !strings.Contains(w.Group.Cause, "deadline exceeded") || w.Group.Kind != "timeout" {
				t.Fatalf("cause = %q, kind = %q, want a deadline exceeded cause and kind timeout", w.Group.Cause, w.Group.Kind)
			}
			if w.Group.Cause == context.DeadlineExceeded.Error() {
				bare = &w
			}
		}
		if bare != nil {
			break
		}
	}
	if bare == nil {
		t.Fatal("never saw the bare deadline cause (no ack failed) in 60 runs")
	}
	if !slices.Equal(bare.Group.TaskIDs, []string{"b1", "b2", "b3"}) {
		t.Errorf("task-ids = %v, want [b1 b2 b3]", bare.Group.TaskIDs)
	}
}

func TestFailBufferedTasks_causeIsBounded(t *testing.T) {
	out := captureLogger(t)
	srv, _ := ackServer(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(strings.Repeat("x", 1<<20)))
	})

	newTestClient(srv).failBufferedTasks(context.Background(), nil, closedTasks("b1"))

	got := leftWarnings(t, out.String())
	if len(got) != 1 {
		t.Fatalf("%d warnings, want 1:\n%s", len(got), out.String())
	}
	if len(got[0].Group.Cause) == 0 || len(got[0].Group.Cause) > maxErrorBody {
		t.Errorf("cause length = %d, want 1..%d", len(got[0].Group.Cause), maxErrorBody)
	}
	if !strings.Contains(got[0].Group.Cause, "500") || got[0].Group.Kind != "http status 500" {
		t.Errorf("cause = %.80q, kind = %q, want status 500", got[0].Group.Cause, got[0].Group.Kind)
	}
	if len(got[0].Raw) > 4<<10 {
		t.Errorf("log line = %d bytes, want at most 4 KiB", len(got[0].Raw))
	}
}

func TestFailBufferedTasks_unauthorizedStopsAndLogsTheCause(t *testing.T) {
	out := captureLogger(t)
	srv, acks := ackServer(t, func(_ int, w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprintf(w, `{"code":%d}`, RevokedAPIKeyCode)
	})
	first := restoreTask("first")

	newTestClient(srv).failBufferedTasks(context.Background(), &first, closedTasks("b1", "b2"))

	if n := acks.Load(); n != 1 {
		t.Errorf("%d acks sent, want 1: the key is refused, the others are not tried", n)
	}
	got := leftWarnings(t, out.String())
	if len(got) != 1 {
		t.Fatalf("%d warnings, want 1:\n%s", len(got), out.String())
	}
	if !slices.Equal(got[0].Group.TaskIDs, []string{"first", "b1", "b2"}) {
		t.Errorf("task-ids = %v, want [first b1 b2]", got[0].Group.TaskIDs)
	}
	if got[0].Group.Kind != "revoked api key" || !strings.Contains(got[0].Group.Cause, ErrRevokedAPIKey.Error()) {
		t.Errorf("cause = %q, kind = %q, want the revoked key", got[0].Group.Cause, got[0].Group.Kind)
	}
}

func TestFailBufferedTasks_noWarningWhenEveryAckWorks(t *testing.T) {
	out := captureLogger(t)
	srv, _ := ackServer(t, func(_ int, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

	newTestClient(srv).failBufferedTasks(context.Background(), nil, closedTasks("b1", "b2"))

	if got := leftWarnings(t, out.String()); len(got) != 0 {
		t.Errorf("unexpected warning: %+v", got)
	}
}

func TestStart_AckFailureOnTheNormalPathIsLoggedWithItsCause(t *testing.T) {
	setPollFloor(t, 0)
	out := captureLogger(t)
	var served atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
		switch {
		case r.Method == http.MethodGet && !served.Swap(true):
			_ = json.NewEncoder(w).Encode(getTasksResp{Tasks: []Task{restoreTask("t1")}})
		case r.Method == http.MethodGet:
			<-r.Context().Done()
		default:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("body-x"))
		}
	}))
	defer srv.Close()
	conn := &blockingConnector{entered: make(chan struct{}), release: make(chan struct{})}
	close(conn.release)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		newTestClient(srv).Start(ctx, conn)
	}()
	eventually(t, "the ack failure to be logged", func() bool {
		return strings.Contains(out.String(), "could not push event to ack task")
	})
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Start did not return after the stop")
	}

	var errs []logRecord
	for _, rec := range logRecords(t, out.String()) {
		if rec.Level == "ERROR" && rec.Msg == "could not push event to ack task" {
			errs = append(errs, rec)
		}
	}
	if len(errs) != 1 {
		t.Fatalf("ack failure ERROR lines = %+v, want exactly 1:\n%s", errs, out.String())
	}
	if errs[0].Group.TaskID != "t1" || !strings.Contains(errs[0].Group.Error, "500") || !strings.Contains(errs[0].Group.Error, "body-x") {
		t.Errorf("task-id = %q, error = %q, want t1 and an error with 500 and body-x", errs[0].Group.TaskID, errs[0].Group.Error)
	}
}
