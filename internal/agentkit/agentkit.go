// Package agentkit is a small, dependency-free helper for agents that run
// behind the engine's fronted contract: it serves the per-step HTTP request on
// a unix socket and makes a single model call through the per-run proxy.
package agentkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	headerProxyURL = "X-Agenthof-Proxy-URL"
	headerRunToken = "X-Agenthof-Run-Token"

	maxRequestBytes  = 1 << 20
	maxResponseBytes = 8 << 20
)

// Msg is one chat message.
type Msg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Request is the per-step input the engine posts to the agent.
type Request struct {
	Input     string            `json:"input"`
	Artifacts map[string]string `json:"artifacts"`
	Agent     string            `json:"agent"`
}

// Result is what the agent returns for a step.
type Result struct {
	Artifact string `json:"artifact"`
	Success  bool   `json:"success"`
	Reason   string `json:"reason"`
}

// Handler runs one step. proxyURL and runToken are the per-run gateway
// coordinates the engine supplied with the request.
type Handler func(ctx context.Context, proxyURL, runToken string, req Request) Result

func handlerFor(h Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req Request
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBytes)).Decode(&req); err != nil {
			http.Error(w, "bad request body", http.StatusBadRequest)
			return
		}
		proxyURL := r.Header.Get(headerProxyURL)
		runToken := r.Header.Get(headerRunToken)
		var res Result
		if proxyURL == "" || runToken == "" {
			res = Result{Reason: "missing proxy URL or run token headers"}
		} else {
			res = h(r.Context(), proxyURL, runToken, req)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	})
}

// Serve listens on the unix socket at socketPath and serves the fronted
// contract, calling h once per POST. It blocks until the listener fails.
func Serve(socketPath string, h Handler) error {
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: handlerFor(h)}
	return srv.Serve(ln)
}

const unixScheme = "unix://"

// clientAndBase returns the client and URL base for a proxy URL. An http(s)
// proxy uses a copy of the caller's client; a unix:// proxy gets a per-call
// client that dials the socket, with a placeholder host. Neither follows
// redirects.
func clientAndBase(client *http.Client, proxyURL string) (*http.Client, string) {
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if path, ok := strings.CutPrefix(proxyURL, unixScheme); ok {
		return &http.Client{
			CheckRedirect: noRedirect,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, "unix", path)
				},
			},
		}, "http://agenthof"
	}
	c := http.Client{}
	if client != nil {
		c = *client
	}
	c.CheckRedirect = noRedirect
	return &c, strings.TrimRight(proxyURL, "/")
}

// ChatOnce makes one chat completion call through the per-run proxy and
// returns the first choice's message content. Redirects are never followed:
// the proxy is a trust boundary. For a unix:// proxy the passed *http.Client is
// ignored and a per-call unix-dialing client is used.
func ChatOnce(ctx context.Context, client *http.Client, proxyURL, runToken, model string, messages []Msg) (string, error) {
	c, base := clientAndBase(client, proxyURL)

	body, err := json.Marshal(struct {
		Model    string `json:"model"`
		Messages []Msg  `json:"messages"`
	}{model, messages})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		base+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+runToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", fmt.Errorf("chat completion: status %d", resp.StatusCode)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", fmt.Errorf("chat completion: decode: %w", err)
	}
	if len(out.Choices) == 0 {
		return "", errors.New("chat completion: no choices")
	}
	return out.Choices[0].Message.Content, nil
}

// EmbedOnce embeds input through the per-run proxy's embeddings door and
// returns the vector. Redirects are never followed; a unix:// proxy is dialed
// the same way as in ChatOnce.
func EmbedOnce(ctx context.Context, client *http.Client, proxyURL, runToken, model, input string) ([]float32, error) {
	c, base := clientAndBase(client, proxyURL)

	body, err := json.Marshal(struct {
		Model string `json:"model"`
		Input string `json:"input"`
	}{model, input})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		base+"/v1/embeddings", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+runToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("embeddings: status %d", resp.StatusCode)
	}
	var out struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("embeddings: decode: %w", err)
	}
	if len(out.Data) == 0 || len(out.Data[0].Embedding) == 0 {
		return nil, errors.New("embeddings: no embedding returned")
	}
	return out.Data[0].Embedding, nil
}

// ChatOnceTemp is ChatOnce with an explicit sampling temperature sent in the
// request body.
func ChatOnceTemp(ctx context.Context, client *http.Client, proxyURL, runToken, model string, messages []Msg, temperature float64) (string, error) {
	c, base := clientAndBase(client, proxyURL)

	body, err := json.Marshal(struct {
		Model       string  `json:"model"`
		Messages    []Msg   `json:"messages"`
		Temperature float64 `json:"temperature"`
	}{model, messages, temperature})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		base+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+runToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", fmt.Errorf("chat completion: status %d", resp.StatusCode)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", fmt.Errorf("chat completion: decode: %w", err)
	}
	if len(out.Choices) == 0 {
		return "", errors.New("chat completion: no choices")
	}
	return out.Choices[0].Message.Content, nil
}

const (
	dateLayout = "2006-01-02"
	dateFloor  = "1970-01-01"
	// dateCeiling is the upper bound of an open-ended range: an open end is
	// truly open, so "from X onward" is literally true.
	dateCeiling = "9999-12-31"
)

const extractPrompt = `You convert a user's question into a date range for filtering notes by
their date. Today is {TODAY} (UTC). Weeks start Monday (ISO-8601).

Reply with ONLY this JSON object and nothing else:
{"from": "YYYY-MM-DD" | null, "to": "YYYY-MM-DD" | null}

Rules:
- from and to are inclusive calendar dates.
- Set BOTH to null when the question names no time window. This is the
  default -- when in doubt, return null.
- Resolve relative phrases against today: "yesterday", "last week" (the
  previous Monday-Sunday), "last month", "past 30 days", "in October"
  (the most recent October on or before today), "Q3 2026".
- Never set a bound later than {TODAY}.
- Do NOT infer a range from topic words like "JWT" or "launch" -- only
  from explicit time expressions.`

// ExtractDateRange asks the model, at temperature 0, to turn a time phrase in
// question into an inclusive date window, then validates the reply
// deterministically. It returns a two-bounded range (an open start is filled
// with the floor, an open end with the far ceiling) and a label describing the
// request. (nil, "", false) means the question named no window: search all
// dates. (nil, "", true) means the extraction could not be read (transport
// error, unparseable or invalid reply); the caller still searches all dates but
// must say so. Extraction never errors the run.
func ExtractDateRange(ctx context.Context, client *http.Client, proxyURL, runToken, chatModel, question string, now time.Time) (rng *DateRange, label string, failed bool) {
	now = now.UTC()
	today := now.Format(dateLayout)
	reply, err := ChatOnceTemp(ctx, client, proxyURL, runToken, chatModel, []Msg{
		{Role: "system", Content: strings.ReplaceAll(extractPrompt, "{TODAY}", today)},
		{Role: "user", Content: question},
	}, 0)
	if err != nil {
		return nil, "", true
	}
	s := strings.TrimSpace(reply)
	var got struct {
		From *string `json:"from"`
		To   *string `json:"to"`
	}
	if err := json.Unmarshal([]byte(s), &got); err != nil {
		// Fallback: tolerate a code fence or prose around the JSON object.
		i, j := strings.IndexByte(s, '{'), strings.LastIndexByte(s, '}')
		if i < 0 || j < i {
			return nil, "", true
		}
		got.From, got.To = nil, nil
		if err := json.Unmarshal([]byte(s[i:j+1]), &got); err != nil {
			return nil, "", true
		}
	}
	if got.From == nil && got.To == nil {
		return nil, "", false
	}
	for _, b := range []*string{got.From, got.To} {
		if b == nil {
			continue
		}
		if _, err := time.Parse(dateLayout, *b); err != nil || *b > today || *b < dateFloor {
			return nil, "", true
		}
	}
	from, to := dateFloor, dateCeiling
	if got.From != nil {
		from = *got.From
	}
	if got.To != nil {
		to = *got.To
	}
	if from > to {
		return nil, "", true
	}
	switch {
	case got.From != nil && got.To != nil:
		label = from + ".." + to
	case got.From != nil:
		label = "from " + from + " onward"
	default:
		label = "up to " + to
	}
	return &DateRange{From: from, To: to}, label, false
}

// Disclosure is the single honest line appended to a rag answer, stating what
// date window was searched. failed distinguishes an extraction that could not
// be read from a question that named no window.
func Disclosure(rng *DateRange, applied, failed bool, label string) string {
	switch {
	case failed:
		return "Could not read a date range from the question; searched all dates."
	case rng == nil:
		return "Searched all dates."
	case !applied:
		return "Date filtering is unavailable on this store; searched all dates."
	default:
		return "Searched " + label + "; undated notes excluded."
	}
}
