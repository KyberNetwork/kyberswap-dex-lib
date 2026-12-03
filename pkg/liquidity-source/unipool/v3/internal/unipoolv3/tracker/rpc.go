package tracker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// Call is one JSON-RPC call and its answer: BatchCall fills Result (the raw `result` member) or Err.
type Call struct {
	Method string
	Params []any
	Result json.RawMessage
	Err    error
}

// RPC is the node the tracker reads through. BatchCall sends the calls (in one or more JSON-RPC batches) and fills
// each call's Result or Err; its own error is a transport failure after the implementation's retries, and then no
// call's answer is to be used. An implementation keeps each answer with its call, never reorders or drops one, and
// honours ctx. go-ethereum's rpc.Client.BatchCallContext has this shape (an adapter is a loop over rpc.BatchElem),
// so an integrator plugs its own client in; HTTPClient is the standard library one.
type RPC interface {
	BatchCall(ctx context.Context, calls []Call) error
}

// RPCError is a JSON-RPC error object a node answered for one call.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if len(e.Data) > 0 {
		return fmt.Sprintf("rpc error %d: %s (data %s)", e.Code, e.Message, e.Data)
	}
	return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message)
}

// HTTPOptions tune HTTPClient. Zero values take the defaults.
type HTTPOptions struct {

	// MaxBatch is the most calls per JSON-RPC batch (default 100; both production nodes answered batches of 1 000).
	MaxBatch int
	// MaxConcurrent is the most batches in flight at once (default 4).
	MaxConcurrent int
	// MaxRetries is how many times a batch is resent after a transport failure, an HTTP 429 or 5xx, or a
	// whole-batch error object (default 5). A call's own error is never retried here: it is the caller's (a
	// "header not found" right after a block is a node lag the caller decides about).
	MaxRetries int
	// Backoff is the first retry's delay, doubled each retry up to 8 s (default 250 ms).
	Backoff time.Duration
	// Timeout bounds one HTTP request (default 60 s); ctx bounds the whole call.
	Timeout time.Duration
	// Client is the HTTP client (default a new one with Timeout).
	Client *http.Client
}

// HTTPClient is a JSON-RPC 2.0 client over net/http. The endpoint URL often carries an API key: it never appears in
// an error this client returns (a transport error is unwrapped from its *url.Error).
type HTTPClient struct {
	url  string
	opt  HTTPOptions
	mu   sync.Mutex
	next uint64
}

// NewHTTPClient returns a client of the node at endpoint.
func NewHTTPClient(endpoint string, opt HTTPOptions) *HTTPClient {
	if opt.MaxBatch <= 0 {
		opt.MaxBatch = 100
	}
	if opt.MaxConcurrent <= 0 {
		opt.MaxConcurrent = 4
	}
	if opt.MaxRetries < 0 {
		opt.MaxRetries = 0
	} else if opt.MaxRetries == 0 {
		opt.MaxRetries = 5
	}
	if opt.Backoff <= 0 {
		opt.Backoff = 250 * time.Millisecond
	}
	if opt.Timeout <= 0 {
		opt.Timeout = 60 * time.Second
	}
	if opt.Client == nil {
		opt.Client = &http.Client{Timeout: opt.Timeout}
	}
	return &HTTPClient{url: endpoint, opt: opt}
}

type envelope struct {
	JSONRPC string `json:"jsonrpc"`
	ID      uint64 `json:"id"`
	Method  string `json:"method"`
	Params  []any  `json:"params"`
}

type response struct {
	ID     uint64          `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *RPCError       `json:"error"`
}

// BatchCall implements RPC.
func (c *HTTPClient) BatchCall(ctx context.Context, calls []Call) error {
	if len(calls) == 0 {
		return nil
	}
	sem := make(chan struct{}, c.opt.MaxConcurrent)
	errs := make(chan error, (len(calls)+c.opt.MaxBatch-1)/c.opt.MaxBatch)
	var wg sync.WaitGroup
	for start := 0; start < len(calls); start += c.opt.MaxBatch {
		part := calls[start:min(start+c.opt.MaxBatch, len(calls))]
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return ctx.Err()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if err := c.send(ctx, part); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	return <-errs // nil when the channel is empty
}

func (c *HTTPClient) ids(n int) uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	first := c.next + 1
	c.next += uint64(n)
	return first
}

func (c *HTTPClient) send(ctx context.Context, part []Call) error {
	first := c.ids(len(part))
	envs := make([]envelope, len(part))
	for i, call := range part {
		p := call.Params
		if p == nil {
			p = []any{}
		}
		envs[i] = envelope{JSONRPC: "2.0", ID: first + uint64(i), Method: call.Method, Params: p}
	}
	body, err := json.Marshal(envs)
	if err != nil {
		return err
	}
	delay := c.opt.Backoff
	for attempt := 0; ; attempt++ {
		resps, retry, err := c.post(ctx, body)
		if err == nil {
			return assign(part, first, resps)
		}
		if !retry || attempt >= c.opt.MaxRetries || ctx.Err() != nil {
			return fmt.Errorf("rpc %s (+%d calls): %w", part[0].Method, len(part)-1, err)
		}
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
		delay = min(2*delay, 8*time.Second)
	}
}

// post sends one batch; retry says whether the failure is worth resending.
func (c *HTTPClient) post(ctx context.Context, body []byte) ([]response, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, false, sanitize(err)
	}
	req.Header.Set("content-type", "application/json")
	resp, err := c.opt.Client.Do(req)
	if err != nil {
		return nil, true, sanitize(err)
	}
	defer resp.Body.Close() //nolint:errcheck // a read body's close error changes no answer
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, true, sanitize(err)
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return nil, true, fmt.Errorf("http %d", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("http %d: %.200s", resp.StatusCode, raw)
	}
	var resps []response
	if err := json.Unmarshal(raw, &resps); err != nil {
		// a node answers a whole-batch failure (rate limit, batch too large) with one error object
		var one response
		if json.Unmarshal(raw, &one) == nil && one.Error != nil {
			return nil, true, one.Error
		}
		return nil, false, fmt.Errorf("undecodable response (%d bytes): %w", len(raw), err)
	}
	return resps, false, nil
}

func assign(part []Call, first uint64, resps []response) error {
	seen := make([]bool, len(part))
	for _, r := range resps {
		i := r.ID - first
		if r.ID < first || i >= uint64(len(part)) || seen[i] {
			return fmt.Errorf("rpc: response id %d matches no pending call", r.ID)
		}
		seen[i] = true
		if r.Error != nil {
			part[i].Err = fmt.Errorf("%s: %w", part[i].Method, r.Error)
			continue
		}
		part[i].Result = r.Result
		part[i].Err = nil
	}
	for i, ok := range seen {
		if !ok {
			return fmt.Errorf("rpc: no response to call %d (%s)", i, part[i].Method)
		}
	}
	return nil
}

// sanitize drops the request URL (and with it any API key) from a transport error.
func sanitize(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s: %w", ue.Op, ue.Err)
	}
	return err
}
