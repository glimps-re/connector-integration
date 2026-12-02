package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/glimps-re/connector-integration/sdk/events"
)

const revokedBody = `{"errors":[{"API Key":"revoked api key"}],"code":2}`

// pollConsole answers every route with 401 while revoked or with failStatus
// when set; otherwise it serves the queued tasks on GET /tasks, one per poll,
// and holds an empty poll open. Hanging polls block until the client gives up.
type pollConsole struct {
	revoked    atomic.Bool
	failStatus atomic.Int32
	hangPolls  atomic.Int32
	ackStatus  atomic.Int32
	polls      atomic.Int32

	mu    sync.Mutex
	queue []Task
}

func (p *pollConsole) push(t Task) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queue = append(p.queue, t)
}

func (p *pollConsole) handler(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
	isPoll := r.Method == http.MethodGet && r.URL.Path == basePath+"/tasks"
	if isPoll {
		p.polls.Add(1)
	}
	switch {
	case p.revoked.Load():
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, revokedBody)
		return
	case p.failStatus.Load() != 0:
		w.WriteHeader(int(p.failStatus.Load()))
		return
	case r.URL.Path == basePath+"/events" && p.ackStatus.Load() != 0:
		w.WriteHeader(int(p.ackStatus.Load()))
		_, _ = io.WriteString(w, revokedBody)
		return
	case !isPoll:
		w.WriteHeader(http.StatusOK)
		return
	}
	if p.hangPolls.Load() > 0 {
		p.hangPolls.Add(-1)
		<-r.Context().Done()
		return
	}
	p.mu.Lock()
	var out []Task
	if len(p.queue) > 0 {
		out = p.queue[:1]
		p.queue = p.queue[1:]
	}
	p.mu.Unlock()
	if out == nil {
		select {
		case <-r.Context().Done():
		case <-time.After(200 * time.Millisecond):
			_ = json.NewEncoder(w).Encode(getTasksResp{})
		}
		return
	}
	_ = json.NewEncoder(w).Encode(getTasksResp{Tasks: out})
}

func fastBackoff(t *testing.T, minWait, maxWait time.Duration) {
	t.Helper()
	prevMin, prevMax := pollBackoffMin, pollBackoffMax
	pollBackoffMin, pollBackoffMax = minWait, maxWait
	t.Cleanup(func() { pollBackoffMin, pollBackoffMax = prevMin, prevMax })
}

// startPolling runs tasks() until the test ends and waits for its goroutine.
func startPolling(t *testing.T, c ConnectorManagerClient) <-chan Task {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	tasks := c.tasks(ctx)
	t.Cleanup(func() {
		cancel()
		for range tasks {
		}
	})
	return tasks
}

func receive(t *testing.T, tasks <-chan Task, within time.Duration) Task {
	t.Helper()
	select {
	case task, ok := <-tasks:
		if !ok {
			t.Fatal("tasks channel closed: the polling stopped")
		}
		return task
	case <-time.After(within):
		t.Fatalf("no task within %s", within)
	}
	return Task{}
}

func TestTasks_KeepsPollingWhileRevokedAndResumesAfter(t *testing.T) {
	fastBackoff(t, 10*time.Millisecond, 40*time.Millisecond)
	p := &pollConsole{}
	p.revoked.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(p.handler))
	t.Cleanup(srv.Close)
	rec := &refusals{}
	c := newTestClient(srv)
	c.auth.onRefused = rec.record

	tasks := startPolling(t, c)
	eventually(t, "the key to be seen refused", func() bool { return len(rec.get()) == 1 })
	// The metrics push is refused first: the polling must not fetch the tasks
	// then, but it must keep trying.
	time.Sleep(150 * time.Millisecond)
	select {
	case _, ok := <-tasks:
		t.Fatalf("channel event while revoked (open=%v)", ok)
	default:
	}

	p.push(restoreTask("after"))
	p.revoked.Store(false)
	if got := receive(t, tasks, 5*time.Second); got.ID != "after" {
		t.Errorf("task = %q, want %q", got.ID, "after")
	}
	eventually(t, "the key to be seen accepted", func() bool { return len(rec.get()) == 2 })
	if got := rec.get(); !got[0] || got[1] {
		t.Errorf("OnKeyRefused calls = %v, want [true false]", got)
	}
}

func TestTasks_HangingPollTimesOutAndPollingContinues(t *testing.T) {
	fastBackoff(t, 10*time.Millisecond, 40*time.Millisecond)
	prev := requestTimeout
	requestTimeout = 200 * time.Millisecond
	t.Cleanup(func() { requestTimeout = prev })

	p := &pollConsole{}
	p.hangPolls.Store(2)
	p.push(restoreTask("after-hang"))
	srv := httptest.NewServer(http.HandlerFunc(p.handler))
	t.Cleanup(srv.Close)
	c := NewConnectorManagerClient(context.Background(), ConnectorManagerClientConfig{URL: srv.URL, APIKey: "key"})

	tasks := startPolling(t, c)
	if got := receive(t, tasks, 5*time.Second); got.ID != "after-hang" {
		t.Errorf("task = %q, want %q", got.ID, "after-hang")
	}
	if n := p.polls.Load(); n < 3 {
		t.Errorf("%d polls, want at least 3 (2 hung, 1 served)", n)
	}
}

func TestTasks_NoTightLoopOnErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prepare func(*pollConsole)
	}{
		{"server error", func(p *pollConsole) { p.failStatus.Store(http.StatusInternalServerError) }},
		{"revoked key", func(p *pollConsole) { p.revoked.Store(true) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const minWait, maxWait, run = 40 * time.Millisecond, 80 * time.Millisecond, 600 * time.Millisecond
			fastBackoff(t, minWait, maxWait)
			p := &pollConsole{}
			tc.prepare(p)
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				p.handler(w, r)
			}))
			t.Cleanup(srv.Close)

			startPolling(t, newTestClient(srv))
			eventually(t, "polling to go on after errors", func() bool { return requests.Load() >= 4 })
			from := requests.Load()
			time.Sleep(run)
			// Each round sends at most 2 requests (metrics, tasks) and waits at
			// least 80 % of minWait before the next one.
			limit := int32(2 * (run/(minWait*8/10) + 1))
			if n := requests.Load() - from; n > limit {
				t.Errorf("%d requests in %s, want at most %d (backoff)", n, run, limit)
			}
		})
	}
}

func TestPollBackOff_GrowsAndStaysBounded(t *testing.T) {
	b := newPollBackOff()
	if d := b.next(); d < pollBackoffMin*8/10 || d > pollBackoffMin*12/10 {
		t.Errorf("first wait = %s, want %s ± 20 %%", d, pollBackoffMin)
	}
	var last time.Duration
	for range 30 {
		last = b.next()
		if last < pollBackoffMin*8/10 || last > pollBackoffMax {
			t.Fatalf("wait = %s, want within [%s, %s]", last, pollBackoffMin*8/10, pollBackoffMax)
		}
	}
	if last < pollBackoffMax*8/10 {
		t.Errorf("wait after 30 errors = %s, want near %s", last, pollBackoffMax)
	}
	b.Reset()
	if d := b.next(); d > pollBackoffMin*12/10 {
		t.Errorf("wait after a reset = %s, want %s ± 20 %%", d, pollBackoffMin)
	}
}

func TestSleepCtx_StopsAtCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if sleepCtx(ctx, time.Hour) {
		t.Error("sleepCtx waited although ctx was cancelled")
	}
	if !sleepCtx(context.Background(), time.Millisecond) {
		t.Error("sleepCtx reported a cancel without one")
	}
}

func TestStart_AckRefusedDoesNotStopStart(t *testing.T) {
	fastBackoff(t, 10*time.Millisecond, 40*time.Millisecond)
	p := &pollConsole{}
	p.ackStatus.Store(http.StatusUnauthorized)
	p.push(restoreTask("first"))
	srv := httptest.NewServer(http.HandlerFunc(p.handler))
	t.Cleanup(srv.Close)
	conn := &countingConnector{}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		newTestClient(srv).Start(ctx, conn)
	}()
	eventually(t, "the first task to run", func() bool { return conn.restores.Load() == 1 })
	p.push(restoreTask("second"))
	eventually(t, "a task after a refused ack", func() bool { return conn.restores.Load() == 2 })
	select {
	case <-done:
		t.Fatal("Start returned after a refused acknowledgement")
	default:
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Start did not return after the stop")
	}
}

type countingConnector struct {
	restores atomic.Int32
}

func (*countingConnector) Start(context.Context) error                      { return nil }
func (*countingConnector) Stop(context.Context) error                       { return nil }
func (*countingConnector) Configure(context.Context, json.RawMessage) error { return nil }
func (*countingConnector) Status() ConnectorStatus                          { return Started }
func (c *countingConnector) Restore(context.Context, RestoreActionContent) error {
	c.restores.Add(1)
	return nil
}

func TestHealthLog_ErrorOnlyOnStateChange(t *testing.T) {
	var buf bytes.Buffer
	h := healthLog{what: "console polling", log: slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	revoked := unauthorizedError(http.StatusUnauthorized, []byte(revokedBody))
	down := NewHTTPError(http.StatusServiceUnavailable, nil)

	for _, err := range []error{nil, revoked, revoked, revoked, down, down, nil, nil, down} {
		h.report(err)
	}

	count := map[string]int{}
	for line := range strings.SplitSeq(strings.TrimSpace(buf.String()), "\n") {
		var rec struct{ Level string }
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		count[rec.Level]++
	}
	want := map[string]int{"ERROR": 3, "DEBUG": 3, "INFO": 1}
	for level, n := range want {
		if count[level] != n {
			t.Errorf("%s lines = %d, want %d (log:\n%s)", level, count[level], n, buf.String())
		}
	}
}

func TestErrorKind(t *testing.T) {
	timeoutErr := &url.Error{Op: "Get", URL: "http://x", Err: timeoutError{}}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{unauthorizedError(401, []byte(revokedBody)), "revoked api key"},
		{unauthorizedError(401, []byte(`{"code":1}`)), "invalid api key"},
		{unauthorizedError(401, []byte(`not json`)), "unauthorized"},
		{NewHTTPError(500, nil), "http status 500"},
		{context.DeadlineExceeded, "timeout"},
		{timeoutErr, "timeout"},
		{errors.New("connection refused"), "transport error"},
	} {
		if got := errorKind(tc.err); got != tc.want {
			t.Errorf("errorKind(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

func TestUnauthorizedError_MatchesTheGenericSentinel(t *testing.T) {
	for _, body := range []string{revokedBody, `{"code":1}`, `{}`} {
		err := unauthorizedError(http.StatusUnauthorized, []byte(body))
		if !errors.Is(err, ErrUnauthorizedConnector) {
			t.Errorf("body %s: %v does not match ErrUnauthorizedConnector", body, err)
		}
		var httpErr HTTPError
		if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusUnauthorized {
			t.Errorf("body %s: %v does not carry the HTTP 401", body, err)
		}
	}
}

func TestNewConnectorManagerClient_BoundsRequestsAndKeepsDefaultTransport(t *testing.T) {
	before := http.DefaultTransport.(*http.Transport).TLSClientConfig
	for _, insecure := range []bool{false, true} {
		c := NewConnectorManagerClient(context.Background(), ConnectorManagerClientConfig{URL: "http://x", Insecure: insecure})
		if c.httpClient == http.DefaultClient || c.httpClient.Timeout != requestTimeout {
			t.Errorf("insecure=%v: client timeout = %s, want an own client with %s", insecure, c.httpClient.Timeout, requestTimeout)
		}
	}
	if http.DefaultTransport.(*http.Transport).TLSClientConfig != before {
		t.Error("the insecure mode changed the TLS settings of http.DefaultTransport")
	}
}

func TestCall_GetRetryResendsTheBody(t *testing.T) {
	var calls atomic.Int32
	var bodies sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		var b strings.Builder
		_, _ = io.Copy(&b, io.LimitReader(r.Body, 1<<10))
		bodies.Store(n, b.String())
		if n == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	if err := newTestClient(srv).call(context.Background(), http.MethodGet, "tasks", map[string]int{"a": 1}, nil); err != nil {
		t.Fatalf("call: %v", err)
	}
	for i := int32(1); i <= 2; i++ {
		if b, _ := bodies.Load(i); b != `{"a":1}` {
			t.Errorf("attempt %d body = %q, want %q", i, b, `{"a":1}`)
		}
	}
}

// refusals records the calls of OnKeyRefused.
type refusals struct {
	mu    sync.Mutex
	calls []bool
}

func (r *refusals) record(refused bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, refused)
}

func (r *refusals) get() []bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]bool(nil), r.calls...)
}

func TestOnKeyRefused_CalledOnChangesOnly(t *testing.T) {
	fastBackoff(t, 10*time.Millisecond, 40*time.Millisecond)
	p := &pollConsole{}
	srv := httptest.NewServer(http.HandlerFunc(p.handler))
	t.Cleanup(srv.Close)
	rec := &refusals{}
	c := NewConnectorManagerClient(context.Background(), ConnectorManagerClientConfig{URL: srv.URL, APIKey: "key", OnKeyRefused: rec.record})

	startPolling(t, c)
	eventually(t, "a first accepted poll", func() bool { return p.polls.Load() >= 1 })
	if got := rec.get(); len(got) != 0 {
		t.Fatalf("calls while the key was always accepted = %v, want none", got)
	}
	p.revoked.Store(true)
	before := p.polls.Load()
	eventually(t, "the refusal", func() bool { return len(rec.get()) == 1 })
	time.Sleep(150 * time.Millisecond)
	p.revoked.Store(false)
	eventually(t, "the acceptance", func() bool { return len(rec.get()) == 2 && p.polls.Load() > before })
	time.Sleep(100 * time.Millisecond)
	if got := rec.get(); len(got) != 2 || !got[0] || got[1] {
		t.Errorf("calls = %v, want [true false]", got)
	}
}

func TestAuthState_ConcurrentSetsCallBackInChangeOrder(t *testing.T) {
	rec := &refusals{}
	s := &authState{onRefused: rec.record}
	var wg sync.WaitGroup
	for i := range 200 {
		wg.Go(func() { s.set(i%2 == 0) })
	}
	wg.Wait()
	eventually(t, "the delivery to end", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return !s.delivering
	})
	calls := rec.get()
	for i, refusedCall := range calls {
		if refusedCall != (i%2 == 0) {
			t.Fatalf("calls = %v: not alternating from true", calls)
		}
	}
	s.mu.Lock()
	state := s.refused
	s.mu.Unlock()
	if final := len(calls) > 0 && calls[len(calls)-1]; final != state {
		t.Errorf("last call %v does not match the final state %v", final, state)
	}
}

func TestOnKeyRefused_CallbackSendingToTheConsoleDoesNotBlockPolling(t *testing.T) {
	fastBackoff(t, 10*time.Millisecond, 40*time.Millisecond)
	p := &pollConsole{}
	p.revoked.Store(true)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		p.handler(w, r)
	}))
	t.Cleanup(srv.Close)
	rec := &refusals{}
	var notifyErrs sync.Map
	var c ConnectorManagerClient
	c = NewConnectorManagerClient(context.Background(), ConnectorManagerClientConfig{
		URL:    srv.URL,
		APIKey: "key",
		OnKeyRefused: func(refused bool) {
			// What a handler logging through the console does.
			err := c.Notify(context.Background(), events.LogEvent{Message: "key refused"})
			notifyErrs.Store(refused, err)
			rec.record(refused)
		},
	})

	startPolling(t, c)
	eventually(t, "the refusal", func() bool { return len(rec.get()) == 1 })
	after := requests.Load()
	eventually(t, "polling to go on after the callback", func() bool { return requests.Load() >= after+3 })
	p.revoked.Store(false)
	eventually(t, "the acceptance", func() bool { return len(rec.get()) == 2 })
	if err, _ := notifyErrs.Load(true); err == nil || !errors.Is(err.(error), ErrUnauthorizedConnector) {
		t.Errorf("Notify while refused = %v, want ErrUnauthorizedConnector", err)
	}
	if err, _ := notifyErrs.Load(false); err != nil {
		t.Errorf("Notify once accepted = %v, want nil", err)
	}
}

func TestRetryDo_BadGatewayBodiesAreClosed(t *testing.T) {
	var closed atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, strings.Repeat("x", 128))
	}))
	t.Cleanup(srv.Close)
	c := newTestClient(srv)
	c.httpClient.Transport = closeCounter{next: http.DefaultTransport, closed: &closed, opened: new(atomic.Int32)}

	err := c.call(context.Background(), http.MethodGet, "tasks", nil, nil)
	var httpErr HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusBadGateway {
		t.Fatalf("err = %v, want an HTTP 502", err)
	}
	opened := c.httpClient.Transport.(closeCounter).opened.Load()
	if opened < 2 || closed.Load() != opened {
		t.Errorf("%d bodies closed of %d answers, want all of them (at least 2 attempts)", closed.Load(), opened)
	}
}

// closeCounter counts the response bodies it hands out and those closed.
type closeCounter struct {
	next   http.RoundTripper
	closed *atomic.Int32
	opened *atomic.Int32
}

func (c closeCounter) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := c.next.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	c.opened.Add(1)
	resp.Body = countingBody{ReadCloser: resp.Body, closed: c.closed}
	return resp, nil
}

type countingBody struct {
	io.ReadCloser
	closed *atomic.Int32
}

func (b countingBody) Close() error {
	b.closed.Add(1)
	return b.ReadCloser.Close()
}

func TestCall_PostIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(srv.Close)

	err := newTestClient(srv).Notify(context.Background(), events.TaskEvent{TaskID: "t1"})
	var httpErr HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusBadGateway {
		t.Errorf("err = %v, want an HTTP 502", err)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("POST sent %d times, want once", n)
	}
}

func TestCall_ResponseBodyIsBounded(t *testing.T) {
	big := strings.Repeat("x", 4*maxErrorBody)
	for _, tc := range []struct {
		name     string
		status   int
		size     int64
		wantHTTP bool
	}{
		{"200 over the limit", http.StatusOK, maxResponseBody + 1, false},
		{"500 cut in the error", http.StatusInternalServerError, int64(len(big)), true},
		{"401 cut in the error", http.StatusUnauthorized, int64(len(big)), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.CopyN(w, strings.NewReader(strings.Repeat(big, int(tc.size/int64(len(big)))+1)), tc.size)
			}))
			t.Cleanup(srv.Close)

			err := newTestClient(srv).call(context.Background(), http.MethodGet, "config", nil, new(getConfigResponse))
			if err == nil {
				t.Fatal("call succeeded, want an error")
			}
			var httpErr HTTPError
			isHTTP := errors.As(err, &httpErr)
			if isHTTP != tc.wantHTTP {
				t.Fatalf("err = %.200v, HTTPError = %v, want %v", err, isHTTP, tc.wantHTTP)
			}
			if isHTTP && len(httpErr.Body) != maxErrorBody {
				t.Errorf("HTTPError body = %d bytes, want %d", len(httpErr.Body), maxErrorBody)
			}
		})
	}
}
