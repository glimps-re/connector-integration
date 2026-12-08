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
	"github.com/glimps-re/go-gdetect/pkg/gdetect"
	gdetectmock "github.com/glimps-re/go-gdetect/pkg/gdetect/mock"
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
	setPollFloor(t, 0)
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
	setPollFloor(t, 0)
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

func setPollFloor(t *testing.T, d time.Duration) {
	t.Helper()
	prev := pollFloor
	pollFloor = d
	t.Cleanup(func() { pollFloor = prev })
}

func TestErrorBody_CopiesAndBounds(t *testing.T) {
	t.Run("big body is cut and not aliased", func(t *testing.T) {
		in := bytes.Repeat([]byte("a"), 8<<20)
		out := errorBody(in)
		if len(out) != maxErrorBody {
			t.Fatalf("len = %d, want %d", len(out), maxErrorBody)
		}
		if cap(out) > maxErrorBody {
			t.Errorf("cap = %d, want at most %d: the read buffer is still held", cap(out), maxErrorBody)
		}
		in[0] = 'b'
		if out[0] != 'a' {
			t.Error("changing the input changed the output: aliased")
		}
	})
	t.Run("short body is copied", func(t *testing.T) {
		in := []byte("0123456789")
		out := errorBody(in)
		if !bytes.Equal(out, in) {
			t.Fatalf("out = %q, want %q", out, in)
		}
		in[0] = 'X'
		if out[0] != '0' {
			t.Error("changing the input changed the output: aliased")
		}
		if cap(out) > maxErrorBody {
			t.Errorf("cap = %d, want at most %d", cap(out), maxErrorBody)
		}
	})
	t.Run("body of exactly maxErrorBody", func(t *testing.T) {
		in := bytes.Repeat([]byte("a"), maxErrorBody)
		out := errorBody(in)
		if len(out) != maxErrorBody {
			t.Fatalf("len = %d, want %d", len(out), maxErrorBody)
		}
		in[0] = 'b'
		if out[0] != 'a' {
			t.Error("aliased")
		}
	})
	t.Run("one byte over", func(t *testing.T) {
		if n := len(errorBody(make([]byte, maxErrorBody+1))); n != maxErrorBody {
			t.Errorf("len = %d, want %d", n, maxErrorBody)
		}
	})
	t.Run("nil and empty", func(t *testing.T) {
		if out := errorBody(nil); out != nil {
			t.Errorf("nil body gave %v, want nil", out)
		}
		if out := errorBody([]byte{}); len(out) != 0 {
			t.Errorf("empty body gave %v", out)
		}
	})
}

func TestCall_HTTPErrorBodyDoesNotHoldTheReadBuffer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, strings.Repeat("x", 1<<20))
	}))
	t.Cleanup(srv.Close)

	err := newTestClient(srv).call(context.Background(), http.MethodPost, "config", nil, new(getConfigResponse))
	var httpErr HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("err = %.100v, want an HTTPError", err)
	}
	if len(httpErr.Body) != maxErrorBody || cap(httpErr.Body) > maxErrorBody {
		t.Errorf("body len/cap = %d/%d, want %d/%d at most", len(httpErr.Body), cap(httpErr.Body), maxErrorBody, maxErrorBody)
	}
}

// logLevels counts the records of a JSON log by level and keeps the messages.
func logLevels(t *testing.T, raw string) (count map[string]int, msgs map[string][]string) {
	t.Helper()
	count, msgs = map[string]int{}, map[string][]string{}
	for _, rec := range logRecords(t, raw) {
		count[rec.Level]++
		msgs[rec.Level] = append(msgs[rec.Level], rec.Msg)
	}
	return count, msgs
}

func quotaClient(t *testing.T, srv *httptest.Server, quotaErrs []error) ConnectorManagerClient {
	t.Helper()
	var calls atomic.Int32
	c := newTestClient(srv)
	c.metricsCollector.SetDetectClient(&gdetectmock.MockGDetectSubmitter{
		GetProfileStatusMock: func(context.Context) (gdetect.ProfileStatus, error) {
			i := int(calls.Add(1)) - 1
			if i < len(quotaErrs) {
				return gdetect.ProfileStatus{}, quotaErrs[i]
			}
			return gdetect.ProfileStatus{}, nil
		},
	})
	return c
}

func TestPoll_QuotaErrorsLoggedOnStateChange(t *testing.T) {
	var tasksReqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
		if r.Method == http.MethodGet && r.URL.Path == basePath+"/tasks" {
			tasksReqs.Add(1)
			_ = json.NewEncoder(w).Encode(getTasksResp{})
		}
	}))
	t.Cleanup(srv.Close)

	const n = 5
	errs := make([]error, n)
	for i := range errs {
		errs[i] = errors.New("gmalware unreachable")
	}
	c := quotaClient(t, srv, errs)
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	pushing := healthLog{what: "metrics push", log: log}
	quotas := healthLog{what: "quotas fetch", log: log}

	rounds := n + 2
	for i := range rounds {
		if _, err := c.poll(context.Background(), &pushing, &quotas); err != nil {
			t.Fatalf("poll %d: %v: a quota failure must not fail the round", i, err)
		}
	}

	if got := int(tasksReqs.Load()); got != rounds {
		t.Errorf("GET /tasks = %d, want %d (one per round)", got, rounds)
	}
	count, msgs := logLevels(t, buf.String())
	want := map[string]int{"ERROR": 1, "DEBUG": n - 1, "INFO": 1}
	for level, w := range want {
		if count[level] != w {
			t.Errorf("%s lines = %d, want %d (log:\n%s)", level, count[level], w, buf.String())
		}
	}
	if len(msgs["ERROR"]) == 1 && !strings.HasPrefix(msgs["ERROR"][0], "quotas fetch failed") {
		t.Errorf("ERROR = %q, want a \"quotas fetch failed\" line", msgs["ERROR"][0])
	}
	if len(msgs["INFO"]) == 1 && msgs["INFO"][0] != "quotas fetch works again" {
		t.Errorf("INFO = %q, want \"quotas fetch works again\"", msgs["INFO"][0])
	}
	if pushing.kind != "" || strings.Contains(buf.String(), "metrics push") {
		t.Errorf("the pushing healthLog was touched by quota errors (kind %q, log:\n%s)", pushing.kind, buf.String())
	}
}

func TestPoll_QuotaErrorKindChangeLogsAgain(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
		_ = json.NewEncoder(w).Encode(getTasksResp{})
	}))
	t.Cleanup(srv.Close)
	c := quotaClient(t, srv, []error{
		errors.New("down"), errors.New("down"),
		gdetect.HTTPError{Status: "503 Service Unavailable", Code: http.StatusServiceUnavailable},
		gdetect.HTTPError{Status: "503 Service Unavailable", Code: http.StatusServiceUnavailable},
		gdetect.HTTPError{Status: "401 Unauthorized", Code: http.StatusUnauthorized},
	})
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	pushing := healthLog{what: "metrics push", log: log}
	quotas := healthLog{what: "quotas fetch", log: log}
	for range 6 {
		if _, err := c.poll(context.Background(), &pushing, &quotas); err != nil {
			t.Fatal(err)
		}
	}
	count, _ := logLevels(t, buf.String())
	if count["ERROR"] != 3 || count["DEBUG"] != 2 || count["INFO"] != 1 {
		t.Errorf("levels = %v, want 3 ERROR (one per kind), 2 DEBUG, 1 INFO (log:\n%s)", count, buf.String())
	}
}

func TestPoll_QuotaErrorLogLineIsBounded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
		_ = json.NewEncoder(w).Encode(getTasksResp{})
	}))
	t.Cleanup(srv.Close)
	huge := gdetect.HTTPError{Status: "502 Bad Gateway", Code: http.StatusBadGateway, Body: strings.Repeat("x", 1<<20)}
	c := quotaClient(t, srv, []error{huge, huge})
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	pushing := healthLog{what: "metrics push", log: log}
	quotas := healthLog{what: "quotas fetch", log: log}
	for range 2 {
		if _, err := c.poll(context.Background(), &pushing, &quotas); err != nil {
			t.Fatal(err)
		}
	}
	count, _ := logLevels(t, buf.String())
	if count["ERROR"] != 1 || count["DEBUG"] != 1 {
		t.Fatalf("levels = %v, want 1 ERROR (first failure) and 1 DEBUG (still failing):\n%.300s", count, buf.String())
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d log lines, want 2", len(lines))
	}
	for _, line := range lines {
		if len(line) > 2<<10 {
			t.Errorf("log line = %d bytes, want at most 2 KiB: %.80s", len(line), line)
		}
	}
}

func TestPoll_QuotaFailureIndependentFromPushFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(getTasksResp{})
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	c := quotaClient(t, srv, nil)
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	pushing := healthLog{what: "metrics push", log: log}
	quotas := healthLog{what: "quotas fetch", log: log}
	for range 3 {
		if _, err := c.poll(context.Background(), &pushing, &quotas); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(buf.String(), "quotas fetch") || quotas.kind != "" {
		t.Errorf("quotas healthLog reacted to a push failure (log:\n%s)", buf.String())
	}
	if count, _ := logLevels(t, buf.String()); count["ERROR"] != 1 {
		t.Errorf("ERROR lines = %d, want 1 (log:\n%s)", count["ERROR"], buf.String())
	}
}

func TestPoll_QuotaErrorAtStopIsNotReported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(getTasksResp{})
	}))
	t.Cleanup(srv.Close)
	c := quotaClient(t, srv, []error{context.Canceled})
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	pushing := healthLog{what: "metrics push", log: log}
	quotas := healthLog{what: "quotas fetch", log: log}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = c.poll(ctx, &pushing, &quotas)
	if buf.Len() != 0 || quotas.kind != "" {
		t.Errorf("a quota error after the stop was reported:\n%s", buf.String())
	}
}

// immediateConsole answers every GET /tasks at once and returns the arrival
// times of those requests.
func immediateConsole(t *testing.T) (*httptest.Server, func() []time.Time) {
	t.Helper()
	var mu sync.Mutex
	var times []time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
		if r.Method == http.MethodGet && r.URL.Path == basePath+"/tasks" {
			mu.Lock()
			times = append(times, time.Now())
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(getTasksResp{})
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() []time.Time {
		mu.Lock()
		defer mu.Unlock()
		return append([]time.Time(nil), times...)
	}
}

func pollsWithin(t *testing.T, floor, window time.Duration) []time.Time {
	t.Helper()
	setPollFloor(t, floor)
	srv, times := immediateConsole(t)
	ctx, cancel := context.WithCancel(context.Background())
	tasks := newTestClient(srv).tasks(ctx)
	time.Sleep(window)
	cancel()
	for range tasks {
	}
	return times()
}

func TestTasks_FloorBetweenPollsOnImmediateAnswers(t *testing.T) {
	const floor, window = 50 * time.Millisecond, 500 * time.Millisecond
	got := pollsWithin(t, floor, window)
	if n := len(got); n > 11 {
		t.Errorf("%d GET /tasks in %s with a %s floor, want at most 11", n, window, floor)
	}
	if len(got) < 5 {
		t.Errorf("%d GET /tasks in %s, want at least 5: the floor must not stall the polling", len(got), window)
	}
	for i := 1; i < len(got); i++ {
		// A poll starts before its GET /tasks leaves: allow some jitter.
		if gap := got[i].Sub(got[i-1]); gap < floor/2 {
			t.Errorf("polls %d and %d are %s apart, want about %s at least", i-1, i, gap, floor)
		}
	}

	free := pollsWithin(t, 0, window)
	if len(free) <= 3*len(got) {
		t.Errorf("without floor: %d polls vs %d with it: the test does not measure the floor", len(free), len(got))
	}
}

func TestTasks_FloorStopsAtCancel(t *testing.T) {
	setPollFloor(t, time.Hour)
	srv, times := immediateConsole(t)
	ctx, cancel := context.WithCancel(context.Background())
	tasks := newTestClient(srv).tasks(ctx)
	eventually(t, "the first poll", func() bool { return len(times()) == 1 })
	time.Sleep(100 * time.Millisecond)
	cancel()
	done := make(chan struct{})
	go func() {
		for range tasks {
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the polling goroutine stays in the floor sleep after the cancel")
	}
}

func TestTasks_FloorDoesNotDelayTheErrorBackoff(t *testing.T) {
	setPollFloor(t, time.Hour)
	fastBackoff(t, 10*time.Millisecond, 20*time.Millisecond)
	p := &pollConsole{}
	p.failStatus.Store(http.StatusInternalServerError)
	srv := httptest.NewServer(http.HandlerFunc(p.handler))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	tasks := newTestClient(srv).tasks(ctx)
	t.Cleanup(func() {
		cancel()
		for range tasks {
		}
	})
	eventually(t, "several error rounds well within one floor", func() bool { return p.polls.Load() >= 5 })
}
