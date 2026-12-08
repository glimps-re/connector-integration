package sdk

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cenkalti/backoff/v5"
	"github.com/glimps-re/connector-integration/sdk/events"
	"github.com/glimps-re/connector-integration/sdk/metrics"
	"github.com/glimps-re/go-gdetect/pkg/gdetect"
)

var LogLevel = &slog.LevelVar{}

var logger = slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: LogLevel})).WithGroup("connectors-manager-client")

const (
	// Error code
	InvalidAPIKeyCode     = 1
	RevokedAPIKeyCode     = 2
	basePath              = "/api/v1/connectors"
	taskChannelBufferSize = 10
)

type APIErrorResponse struct {
	Code int `json:"code"`
}

var (
	// ErrUnauthorizedConnector is returned when the console refuses the
	// connector's API key (HTTP 401).
	ErrUnauthorizedConnector = errors.New("connector's api key is either revoked or invalid")
	// ErrRevokedAPIKey is returned when the console refuses the key as revoked.
	// errors.Is matches it with ErrUnauthorizedConnector too.
	ErrRevokedAPIKey = fmt.Errorf("%w (revoked)", ErrUnauthorizedConnector)
	// ErrInvalidAPIKey is returned when the console does not know the key.
	// errors.Is matches it with ErrUnauthorizedConnector too.
	ErrInvalidAPIKey         = fmt.Errorf("%w (invalid, or the connector was deleted)", ErrUnauthorizedConnector)
	ErrNoHelmConfig          = errors.New("no specific helm config for this connector type")
	ErrInvalidConnectorType  = errors.New("invalid connector type")
	ErrNoHelmForConnector    = errors.New("no helm chart available for this connector")
	ErrNoComposeForConnector = errors.New("no docker compose available for this connector")
)

// Context Key that can be used to insert a specific X-Request-Id header
type CtxRequestIDKey struct{}

type ConnectorManagerClientConfig struct {
	URL      string `mapstructure:"url"`
	APIKey   string `mapstructure:"api-key"`
	Insecure bool   `mapstructure:"insecure"`
	// OnKeyRefused, when set, is called with true when the console refuses the
	// connector's API key (any 401, revoked or invalid) and with false at the
	// next request it accepts; only on these changes, from a goroutine of its
	// own, one call at a time and in their order (changes during a call are
	// coalesced, the last call always gives the current state). It must not
	// block, may send requests to the console, and may be called after Start
	// returns (events and acknowledgements still reach the console). Left out
	// when the configuration is read or written (mapstructure, JSON, YAML).
	OnKeyRefused func(refused bool) `mapstructure:"-" json:"-" yaml:"-"`
}

type ConnectorManagerClient struct {
	httpClient       *http.Client
	url              string
	apiKey           string
	metricsCollector *metrics.MetricsCollector
	auth             *authState
}

type ConnectorStatus int

const (
	Started ConnectorStatus = iota
	Stopped
)

// Connector must comply to this interface to be used with manager
type Connector interface {
	Start(ctx context.Context) (err error)
	Stop(ctx context.Context) (err error)
	Configure(ctx context.Context, config json.RawMessage) (err error)
	Restore(ctx context.Context, restoreInfo RestoreActionContent) (err error)
	Status() (status ConnectorStatus)
}

type HTTPError struct {
	StatusCode int
	Body       []byte
}

func (e HTTPError) Error() string {
	return fmt.Sprintf("invalid response from connector manager, %d (%s): %s", e.StatusCode, http.StatusText(e.StatusCode), e.Body)
}

func NewHTTPError(code int, body []byte) HTTPError {
	return HTTPError{
		StatusCode: code,
		Body:       body,
	}
}

type registerRequest struct {
	Version string `json:"version"`
}

// requestTimeout bounds every request to the console, reading the answer
// included: without it a half-open TCP connection (a NAT or firewall dropping
// an idle connection during the 30 s long poll of /tasks) blocks the polling
// forever and silently. A variable for tests.
var requestTimeout = 90 * time.Second

func NewConnectorManagerClient(ctx context.Context, config ConnectorManagerClientConfig) (c ConnectorManagerClient) {
	c.httpClient = &http.Client{Timeout: requestTimeout}
	if config.Insecure {
		// A clone: setting InsecureSkipVerify on http.DefaultTransport would
		// disable the TLS checks of every client of the process.
		transport, ok := http.DefaultTransport.(*http.Transport)
		if ok {
			transport = transport.Clone()
		} else {
			transport = &http.Transport{Proxy: http.ProxyFromEnvironment}
		}
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // optional insecure
		c.httpClient.Transport = transport
	}
	c.url = config.URL
	c.apiKey = config.APIKey
	c.metricsCollector = &metrics.MetricsCollector{}
	c.auth = &authState{onRefused: config.OnKeyRefused}
	return
}

type authState struct {
	mu        sync.Mutex
	refused   bool
	onRefused func(refused bool)
	// delivered is the state last passed to onRefused; delivering is true
	// while a goroutine runs deliver.
	delivered  bool
	delivering bool
}

// set never calls onRefused itself: the callback may send a request (a log
// sent to the console, for one), which ends in set again; calling it here,
// under a lock, would deadlock the polling.
func (s *authState) set(refused bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.refused = refused
	start := s.onRefused != nil && !s.delivering && refused != s.delivered
	if start {
		s.delivering = true
	}
	s.mu.Unlock()
	if start {
		go s.deliver()
	}
}

// deliver calls onRefused, from a single goroutine at a time and with no lock
// held, until the state delivered is the current one. Changes made while a
// call runs are coalesced: the calls alternate and end on the current state.
func (s *authState) deliver() {
	for {
		s.mu.Lock()
		refused := s.refused
		if refused == s.delivered {
			s.delivering = false
			s.mu.Unlock()
			return
		}
		s.delivered = refused
		s.mu.Unlock()
		s.onRefused(refused)
	}
}

var _ events.Notifier = &ConnectorManagerClient{}

func (c ConnectorManagerClient) NewConsoleEventHandler(logLeveler slog.Leveler, unresolvedError map[events.ErrorEventType]string) *events.Handler {
	return events.NewHandler(c, logLeveler, unresolvedError, c.metricsCollector)
}

// NewMetricCollecter returns a MetricCollecter for the connector to report metrics.
// detectClient is used to automatically retrieve quotas from the gdetect API.
func (c ConnectorManagerClient) NewMetricCollecter(detectClient gdetect.GDetectSubmitter) metrics.MetricCollecter {
	c.metricsCollector.SetDetectClient(detectClient)
	return c.metricsCollector
}

type RegistrationInfo struct {
	Stopped          bool                             `json:"stopped"`
	Config           any                              `json:"config"`
	UnresolvedErrors map[events.ErrorEventType]string `json:"unresolved_errors"`
}

func (c ConnectorManagerClient) Register(ctx context.Context, version string, info *RegistrationInfo) (err error) {
	registerReq := registerRequest{
		Version: version,
	}
	err = c.call(ctx, http.MethodPost, "register", registerReq, info)
	if err != nil {
		return
	}
	c.metricsCollector.SetLastStart(time.Now().Unix())
	return
}

type getConfigResponse struct {
	Config json.RawMessage `json:"config"`
}

func (c ConnectorManagerClient) getConfig(ctx context.Context) (config json.RawMessage, err error) {
	resp := new(getConfigResponse)
	err = c.call(ctx, http.MethodGet, "config", nil, &resp)
	if err != nil {
		return
	}
	config = resp.Config
	return
}

// Start polls the console for tasks and runs them on connector until ctx ends.
// It keeps polling, with a bounded backoff, while the console fails or refuses
// the connector's key (see ConnectorManagerClientConfig.OnKeyRefused). At the stop, the tasks already fetched
// but not run are acknowledged with an error within ackTimeout in all. A task
// still running when the delay of the stop ends, or one whose acknowledgement
// does not get through in time, is left to the console's own timeout; a task
// that finishes is acknowledged with its real result.
func (c ConnectorManagerClient) Start(ctx context.Context, connector Connector) {
	logger.Debug("start connector")
	pollCtx, stopPolling := context.WithCancel(ctx)
	defer stopPolling()
	tasks := c.tasks(pollCtx)

	for {
		select {
		case task, chanOpened := <-tasks:
			if !chanOpened {
				logger.Warn("tasks channel is closed")
				return
			}
			logger.Debug("received tasks", "task", task)
			if ctx.Err() != nil {
				c.failBufferedTasks(ctx, &task, tasks)
				return
			}

			var taskError string
			switch task.Action {
			case ActionUpdateConfig:
				config, err := c.getConfig(ctx)
				if err != nil {
					taskError = fmt.Sprintf("error cannot get updated config, error : %v\n", err)
					break
				}
				err = connector.Configure(ctx, config)
				if err != nil {
					taskError = fmt.Sprintf("error reconfiguring connector, error: %v\n", err)
				}
			case ActionStop:
				if connector.Status() == Stopped {
					taskError = "error stopping connector, error: connector is already stopped"
					break
				}
				err := connector.Stop(ctx)
				if err != nil {
					taskError = fmt.Sprintf("error stopping connector, error: %v\n", err)
				}
			case ActionStart:
				if connector.Status() == Started {
					taskError = "error starting connector, error: connector is already started"
					break
				}
				err := connector.Start(ctx)
				if err != nil {
					taskError = fmt.Sprintf("error start connector, error: %s", err)
				}
			case ActionRestore:
				restoreAction := new(RestoreActionContent)
				err := json.Unmarshal(task.Content, restoreAction)
				if err != nil {
					taskError = fmt.Sprintf("error reading restore task, error: %v\n", err.Error())
					break
				}
				if restoreAction.ID == "" {
					taskError = "error reading restore task, the id of the element to restore is not provided"
					break
				}
				err = connector.Restore(ctx, *restoreAction)
				if err != nil {
					taskError = fmt.Sprintf("error restoring element %s, error: %s\n", restoreAction.ID, err.Error())
					logger.Error(taskError)
				}
			}
			if err := c.ackTask(context.WithoutCancel(ctx), task.ID, taskError); err != nil {
				logger.Error("could not push event to ack task", slog.String("task-id", task.ID), slog.String("error", err.Error()))
			}
		case <-ctx.Done():
			logger.Warn("context done", slog.String("reason", ctx.Err().Error()))
			c.failBufferedTasks(ctx, nil, tasks)
			return
		}
	}
}

// ackTimeout bounds each acknowledgement and, at a stop, the draining of the
// tasks left: the stop of the connector must not wait for a console that does
// not answer. A variable for tests.
var ackTimeout = 5 * time.Second

// stoppedTaskError is the error the console shows for a task fetched but
// never run.
const stoppedTaskError = "connector stopped before running the task"

// ackTask acknowledges a task within ackTimeout, or within the deadline of
// ctx when that is sooner. The caller detaches ctx from a cancellation that
// must not cut the acknowledgement.
func (c ConnectorManagerClient) ackTask(ctx context.Context, taskID, taskError string) error {
	ackCtx, cancel := context.WithTimeout(ctx, ackTimeout)
	defer cancel()
	return c.Notify(ackCtx, events.TaskEvent{TaskID: taskID, Error: taskError})
}

// failBufferedTasks acknowledges with an error first, when set, and the tasks
// the console already handed over (they are in its to-ack queue) that Start
// will not run, so that the console shows them at once instead of after its
// ack timeout. It waits for the end of the polling goroutine, which closes
// tasks, and gives up after ackTimeout in all, or when the key is refused.
func (c ConnectorManagerClient) failBufferedTasks(ctx context.Context, first *Task, tasks <-chan Task) {
	deadline, cancel := context.WithTimeout(context.WithoutCancel(ctx), ackTimeout)
	defer cancel()
	var left []string
	var cause error
	fail := func(task Task) (stop bool) {
		err := c.ackTask(deadline, task.ID, stoppedTaskError)
		if err != nil {
			left = append(left, task.ID)
			if cause == nil {
				cause = err
			}
		}
		return errors.Is(err, ErrUnauthorizedConnector)
	}
	stopped := first != nil && fail(*first)
	for !stopped {
		select {
		case task, ok := <-tasks:
			if !ok {
				c.logLeft(left, cause)
				return
			}
			stopped = fail(task)
		case <-deadline.Done():
			if cause == nil {
				cause = deadline.Err()
			}
			stopped = true
		}
	}
	for {
		select {
		case task, ok := <-tasks:
			if !ok {
				c.logLeft(left, cause)
				return
			}
			left = append(left, task.ID)
		default:
			c.logLeft(left, cause)
			return
		}
	}
}

// logLeft logs at WARN the tasks left unacknowledged at the stop, with the
// cause: the first acknowledgement error, or the end of the ack budget when no
// acknowledgement failed.
func (ConnectorManagerClient) logLeft(ids []string, cause error) {
	if len(ids) > 0 {
		logger.Warn("tasks left unacknowledged at the stop",
			slog.Any("task-ids", ids),
			slog.String("cause", loggedError(cause)),
			slog.String("kind", errorKind(cause)))
	}
}

type postEventRequest struct {
	EventType events.EventType `json:"type"`
	Event     json.RawMessage  `json:"event"`
}

func (c ConnectorManagerClient) Notify(ctx context.Context, event any) (err error) {
	reqBody := new(postEventRequest)
	switch event.(type) {
	case events.MitigationEvent:
		reqBody.EventType = events.Mitigation
	case events.TaskEvent:
		reqBody.EventType = events.TaskAck
	case events.LogEvent:
		reqBody.EventType = events.Log
	case events.ErrorEvent:
		reqBody.EventType = events.Error
	case events.ResolutionEvent:
		reqBody.EventType = events.Resolution
	default:
		err = errors.New("invalid type")
		return
	}
	rawEvent, err := json.Marshal(event)
	if err != nil {
		return
	}
	reqBody.Event = rawEvent
	err = c.call(ctx, http.MethodPost, "events", reqBody, nil)
	if err != nil {
		return
	}
	return
}

func (c ConnectorManagerClient) pushMetrics(ctx context.Context, m metrics.ConnectorMetrics) (err error) {
	err = c.call(ctx, http.MethodPost, "metrics", m, nil)
	return
}

// Bounds of the wait between two polls after an error; variables for tests.
var (
	pollBackoffMin = 5 * time.Second
	// pollBackoffMax stays well under the 5 min after which the console shows
	// the connector Unavailable.
	pollBackoffMax = 60 * time.Second
)

// pollFloor is the shortest time between the starts of two polls: a console
// or a proxy that answers at once instead of holding the long poll must not
// make the connector poll in a tight loop. A variable for tests.
var pollFloor = time.Second

// tasks polls the console until ctx ends and hands the tasks over on the
// returned channel, closed at the end. An error, a refused key included, never
// ends the polling: the next poll waits for an exponential backoff with jitter
// between pollBackoffMin and pollBackoffMax, reset by a successful poll. After a
// successful poll the next one starts at least pollFloor after the start of
// this one.
func (c ConnectorManagerClient) tasks(ctx context.Context) (tasks <-chan Task) {
	tasksC := make(chan Task, taskChannelBufferSize) // Buffer to allow multiple tasks to be queued
	tasks = tasksC
	go func(ctx context.Context, tasksC chan<- Task) {
		defer close(tasksC)
		wait := newPollBackOff()
		polling := healthLog{what: "console polling", retry: ", retrying with backoff", log: logger}
		pushing := healthLog{what: "metrics push", retry: ", retrying with backoff", log: logger}
		quotas := healthLog{what: "quotas fetch", log: logger}
		for ctx.Err() == nil {
			start := time.Now()
			fetched, err := c.poll(ctx, &pushing, &quotas)
			if ctx.Err() != nil {
				break
			}
			polling.report(err)
			if err != nil {
				if !sleepCtx(ctx, wait.next()) {
					break
				}
				continue
			}
			wait.Reset()
			if !handOver(ctx, tasksC, fetched) {
				break
			}
			if pause := pollFloor - time.Since(start); pause > 0 && !sleepCtx(ctx, pause) {
				break
			}
		}
		logger.Warn("context done", "reason", ctx.Err())
	}(ctx, tasksC)

	return
}

// poll pushes the metrics, then fetches the tasks. A refused key skips the
// fetch, which the console would refuse as well. A failure to fetch the quotas
// is reported to quotas and does not fail the round.
func (c ConnectorManagerClient) poll(ctx context.Context, pushing, quotas *healthLog) (tasks []Task, err error) {
	if err = c.metricsCollector.GetAndStoreQuotas(ctx); ctx.Err() == nil {
		quotas.report(err)
	}
	m := c.metricsCollector.GetAndReset()
	err = c.pushMetrics(ctx, m)
	if err != nil {
		c.metricsCollector.RestoreCounterMetrics(m)
		if errors.Is(err, ErrUnauthorizedConnector) {
			return nil, err
		}
	}
	if ctx.Err() == nil {
		pushing.report(err)
	}
	return c.getTasks(ctx)
}

// handOver sends the tasks on tasksC; false when ctx ended first.
func handOver(ctx context.Context, tasksC chan<- Task, tasks []Task) bool {
	for i, t := range tasks {
		select {
		case tasksC <- t:
			continue
		default:
		}
		select {
		case tasksC <- t:
		case <-ctx.Done():
			dropped := make([]string, 0, len(tasks)-i)
			for _, d := range tasks[i:] {
				dropped = append(dropped, d.ID)
			}
			logger.Warn("tasks fetched but not handed to Start at the stop", slog.Any("task-ids", dropped))
			return false
		}
	}
	return true
}

type pollBackOff struct {
	*backoff.ExponentialBackOff
}

func newPollBackOff() pollBackOff {
	b := backoff.NewExponentialBackOff()
	b.InitialInterval = pollBackoffMin
	b.MaxInterval = pollBackoffMax
	b.Multiplier = 2
	b.RandomizationFactor = 0.2
	b.Reset()
	return pollBackOff{b}
}

// next is capped at pollBackoffMax: the jitter only shortens the longest wait.
func (b pollBackOff) next() time.Duration {
	return min(b.NextBackOff(), pollBackoffMax)
}

// sleepCtx waits for d; false when ctx ended first.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// healthLog logs the failures of a repeated exchange at ERROR only when its
// state changes (from working to failing, or to another kind of failure) and
// at INFO when it works again, so that a console down or a revoked key does
// not flood the log with one ERROR per attempt. Not safe for concurrent use.
type healthLog struct {
	what  string
	retry string
	kind  string
	log   *slog.Logger
}

// lazyError defers the cut of the error text until the record is handled, so a
// disabled DEBUG level costs nothing.
type lazyError struct{ err error }

func (l lazyError) LogValue() slog.Value { return slog.StringValue(loggedError(l.err)) }

// loggedError returns the text of err cut to maxErrorBody bytes on a rune
// boundary: it may carry a body written by a remote peer.
func loggedError(err error) string {
	msg := err.Error()
	if len(msg) <= maxErrorBody {
		return msg
	}
	cut := maxErrorBody
	for cut > 0 && !utf8.RuneStart(msg[cut]) {
		cut--
	}
	return msg[:cut]
}

func (h *healthLog) report(err error) {
	if err == nil {
		if h.kind != "" {
			h.log.Info(h.what+" works again", slog.String("after", h.kind))
			h.kind = ""
		}
		return
	}
	kind := errorKind(err)
	if kind == h.kind {
		h.log.Debug(h.what+" still failing", slog.String("kind", kind), slog.Any("error", lazyError{err}))
		return
	}
	h.kind = kind
	h.log.Error(h.what+" failed"+h.retry, slog.String("kind", kind), slog.String("error", loggedError(err)))
}

// errorKind classifies err coarsely enough that a repeated failure keeps the
// same kind.
func errorKind(err error) string {
	var httpErr HTTPError
	var gErr gdetect.HTTPError
	var netErr net.Error
	switch {
	case errors.Is(err, ErrRevokedAPIKey):
		return "revoked api key"
	case errors.Is(err, ErrInvalidAPIKey):
		return "invalid api key"
	case errors.Is(err, ErrUnauthorizedConnector):
		return "unauthorized"
	case errors.As(err, &httpErr):
		return fmt.Sprintf("http status %d", httpErr.StatusCode)
	case errors.As(err, &gErr):
		return fmt.Sprintf("http status %d", gErr.Code)
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "timeout"
	default:
		return "transport error"
	}
}

type getTasksResp struct {
	Tasks []Task `json:"tasks"`
}

func (c ConnectorManagerClient) getTasks(ctx context.Context) (tasks []Task, err error) {
	resp := new(getTasksResp)
	err = c.call(ctx, http.MethodGet, "tasks", nil, resp)
	if err != nil {
		return
	}
	tasks = resp.Tasks
	return
}

func (c ConnectorManagerClient) call(ctx context.Context, method string, path string, body any, res any) (err error) {
	reqBody, err := json.Marshal(body)
	if err != nil {
		return
	}
	req, err := c.prepareRequest(ctx, method, path, bytes.NewReader(reqBody))
	if err != nil {
		return
	}
	resp, err := c.retryDo(req)
	if err != nil {
		return
	}
	defer func() {
		if e := resp.Body.Close(); e != nil {
			logger.Warn("could not close response body properly", slog.String("error", e.Error()))
		}
	}()
	var buf bytes.Buffer
	if _, err = io.Copy(&buf, io.LimitReader(resp.Body, maxResponseBody+1)); err != nil {
		return
	}
	if buf.Len() > maxResponseBody {
		return fmt.Errorf("answer of the console to %s is over %d bytes", path, maxResponseBody)
	}
	respBody := buf.Bytes()

	switch resp.StatusCode {
	case http.StatusOK:
		c.auth.set(false)
	case http.StatusUnauthorized:
		err = unauthorizedError(resp.StatusCode, respBody)
		c.auth.set(true)
		// Debug only: the callers get the error, and the polling logs it at
		// ERROR once per change instead of once per request.
		logger.Debug("console refused the api key", slog.String("path", path), slog.String("error", err.Error()))
		return err
	default:
		err = NewHTTPError(resp.StatusCode, errorBody(respBody))
		return
	}

	// we do not want to unmarshal if nil res is provide
	// we do not want to unmarshal if resp is no content
	if res == nil || resp.ContentLength == 0 {
		return
	}
	err = json.Unmarshal(respBody, res)
	if err != nil {
		return
	}
	return
}

// unauthorizedError tells a revoked key from an unknown one when the console's
// answer says which.
func unauthorizedError(status int, body []byte) error {
	reason := ErrUnauthorizedConnector
	apiError := new(APIErrorResponse)
	if err := json.Unmarshal(body, apiError); err != nil {
		logger.Debug("could not parse api error response", slog.String("error", err.Error()))
	}
	switch apiError.Code {
	case InvalidAPIKeyCode:
		reason = ErrInvalidAPIKey
	case RevokedAPIKeyCode:
		reason = ErrRevokedAPIKey
	}
	return errors.Join(reason, NewHTTPError(status, errorBody(body)))
}

// Limits on the answers of the console, which may come from a proxy or a
// hostile peer: maxResponseBody bounds the memory of one answer, maxErrorBody
// what of it goes into errors and logs.
const (
	maxResponseBody = 8 << 20
	maxErrorBody    = 1 << 10
)

// errorBody returns a copy of at most maxErrorBody bytes of body, so that an
// error kept by a caller does not hold the read buffer of the answer.
func errorBody(body []byte) []byte {
	return bytes.Clone(body[:min(len(body), maxErrorBody)])
}

// retryDo retries a GET answered by a 502 or not answered, for up to 3 s. Other
// methods are sent once: the console may have stored a POST (an event, an
// acknowledgement) before the error, and a retry would store it twice.
func (c ConnectorManagerClient) retryDo(req *http.Request) (resp *http.Response, err error) {
	opts := []backoff.RetryOption{
		backoff.WithBackOff(backoff.NewExponentialBackOff()),
		backoff.WithMaxElapsedTime(3 * time.Second),
	}
	if req.Method != http.MethodGet {
		opts = append(opts, backoff.WithMaxTries(1))
	}
	attempt := 0
	resp, err = backoff.Retry(
		req.Context(),
		func() (resp *http.Response, err error) {
			// A retry must send the body again: the previous attempt consumed it.
			if attempt > 0 && req.GetBody != nil {
				req.Body, err = req.GetBody()
				if err != nil {
					return nil, backoff.Permanent(err)
				}
			}
			attempt++
			resp, err = c.httpClient.Do(req) //nolint:gosec // Base URL from client config, not user input
			if err != nil {
				logger.Debug("try http request error", slog.String("error", err.Error()))
				return
			}
			if resp.StatusCode == http.StatusBadGateway {
				logger.Debug("try http request error", slog.String("error", "bad gateway"))
				discardBody(resp.Body)
				return nil, NewHTTPError(http.StatusBadGateway, nil)
			}
			return
		},
		opts...,
	)
	return
}

// maxDiscardedBody bounds the read of an answer thrown away: draining it lets
// the connection be reused, but a hostile peer must not keep us reading.
const maxDiscardedBody = 64 << 10

func discardBody(body io.ReadCloser) {
	if _, err := io.Copy(io.Discard, io.LimitReader(body, maxDiscardedBody)); err != nil {
		logger.Debug("could not drain response body", slog.String("error", err.Error()))
	}
	if err := body.Close(); err != nil {
		logger.Debug("could not close response body", slog.String("error", err.Error()))
	}
}

func (c ConnectorManagerClient) prepareRequest(ctx context.Context, method string, path string, body io.Reader) (req *http.Request, err error) {
	reqURL, err := url.JoinPath(c.url, basePath, path)
	if err != nil {
		return
	}
	req, err = http.NewRequestWithContext(ctx, method, reqURL, body)
	if err != nil {
		return
	}
	req.Header.Add("Authorization", "ApiKey "+c.apiKey)
	req.Header.Add("Content-Type", "application/json")
	v := ctx.Value(CtxRequestIDKey{})
	reqID, ok := v.(string)
	if !ok || reqID == "" {
		reqID = generateReqID()
	}
	req.Header.Add("X-Request-Id", reqID)
	return
}

func generateReqID() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		logger.Error("cannot generate request id", slog.String("error", err.Error()))
		return ""
	}
	return hex.EncodeToString(b)
}
