package agentkit

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// startServe runs Serve on a short unix socket path and returns an HTTP
// client that dials it.
func startServe(t *testing.T, h Handler) *http.Client {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ak")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "a.sock")
	go func() { _ = Serve(sock, h) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if c, err := net.Dial("unix", sock); err == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("socket never came up")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		},
	}}
}

func TestServeRejectsNonPost(t *testing.T) {
	c := startServe(t, func(context.Context, string, string, Request) Result {
		t.Error("handler must not be called")
		return Result{}
	})
	resp, err := c.Get("http://agent/")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", resp.StatusCode)
	}
}

func TestServeMissingProxyCoords(t *testing.T) {
	called := false
	c := startServe(t, func(context.Context, string, string, Request) Result {
		called = true
		return Result{Success: true}
	})
	resp, err := c.Post("http://agent/", "application/json", bytes.NewReader([]byte(`{"input":"x"}`)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var got Result
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Success || got.Reason == "" {
		t.Fatalf("got %+v, want failure with a reason", got)
	}
	if called {
		t.Fatal("handler was called without proxy coordinates")
	}
}

func TestServeHappyPathCallsHandler(t *testing.T) {
	want := Request{Input: "in", Artifacts: map[string]string{"a": "b"}, Agent: "ag"}
	var gotURL, gotTok string
	var gotReq Request
	c := startServe(t, func(_ context.Context, u, tok string, r Request) Result {
		gotURL, gotTok, gotReq = u, tok, r
		return Result{Artifact: "out", Success: true, Reason: "ok"}
	})
	body, _ := json.Marshal(want)
	req, _ := http.NewRequest(http.MethodPost, "http://agent/", bytes.NewReader(body))
	req.Header.Set("X-Agenthof-Proxy-URL", "http://proxy:1")
	req.Header.Set("X-Agenthof-Run-Token", "tok")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var got Result
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if gotURL != "http://proxy:1" || gotTok != "tok" || !reflect.DeepEqual(gotReq, want) {
		t.Fatalf("handler saw %q %q %+v", gotURL, gotTok, gotReq)
	}
	if got != (Result{Artifact: "out", Success: true, Reason: "ok"}) {
		t.Fatalf("result = %+v", got)
	}
}

func TestChatOnceSendsModelAndBearer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("got %s %s", r.Method, r.URL.Path)
		}
		if a := r.Header.Get("Authorization"); a != "Bearer tok" {
			t.Errorf("Authorization = %q", a)
		}
		var b struct {
			Model    string `json:"model"`
			Messages []Msg  `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			t.Error(err)
		}
		if b.Model != "m" || len(b.Messages) != 1 || b.Messages[0] != (Msg{Role: "user", Content: "hi"}) {
			t.Errorf("body = %+v", b)
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hello"}}]}`))
	}))
	defer srv.Close()
	got, err := ChatOnce(context.Background(), srv.Client(), srv.URL, "tok", "m", []Msg{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatal(err)
	}
	if got != "hello" {
		t.Fatalf("got %q", got)
	}
}

func TestChatOnceNon2xxErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	if _, err := ChatOnce(context.Background(), srv.Client(), srv.URL, "tok", "m", nil); err == nil {
		t.Fatal("want error on 500")
	}
}

func TestChatOnceDoesNotFollowRedirects(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("redirect target must not be contacted")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"x"}}]}`))
	}))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	if _, err := ChatOnce(context.Background(), srv.Client(), srv.URL, "tok", "m", nil); err == nil {
		t.Fatal("want error on redirect")
	}
}

func serveUnix(t *testing.T, h http.Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ak")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "gw.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return "unix://" + sock
}

func TestChatOnceOverUnixSocket(t *testing.T) {
	u := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("got %s %s", r.Method, r.URL.Path)
		}
		if a := r.Header.Get("Authorization"); a != "Bearer tok" {
			t.Errorf("Authorization = %q", a)
		}
		var b struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b.Model != "m" {
			t.Errorf("model = %q", b.Model)
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"over-unix"}}]}`))
	}))
	got, err := ChatOnce(context.Background(), nil, u, "tok", "m", []Msg{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatal(err)
	}
	if got != "over-unix" {
		t.Fatalf("got %q", got)
	}
}

func TestChatOnceOverUnixSocketNon2xxErrors(t *testing.T) {
	u := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	}))
	if _, err := ChatOnce(context.Background(), nil, u, "tok", "m", nil); err == nil {
		t.Fatal("want error on 502")
	}
}

func TestEmbedOnceSendsModelAndParsesVector(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/embeddings" {
			t.Errorf("got %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("auth = %q", got)
		}
		var body struct{ Model, Input string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model != "embed" || body.Input != "hello" {
			t.Errorf("body = %+v", body)
		}
		_, _ = w.Write([]byte(`{"data":[{"embedding":[0.5,-1,2.25]}]}`))
	}))
	defer srv.Close()
	got, err := EmbedOnce(context.Background(), srv.Client(), srv.URL+"/", "tok", "embed", "hello")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []float32{0.5, -1, 2.25}) {
		t.Fatalf("got %v", got)
	}
}

func TestEmbedOnceErrors(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"non2xx":    func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "x", http.StatusBadGateway) },
		"empty":     func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"data":[]}`)) },
		"badjson":   func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`nope`)) },
		"redirect":  func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", http.StatusFound) },
		"noembeddn": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"data":[{"embedding":[]}]}`)) },
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(h)
			defer srv.Close()
			if _, err := EmbedOnce(context.Background(), srv.Client(), srv.URL, "tok", "embed", "x"); err == nil {
				t.Fatal("want error")
			}
		})
	}
}

func TestEmbedOnceOverUnixSocket(t *testing.T) {
	u := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			t.Errorf("path = %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"data":[{"embedding":[1,2]}]}`))
	}))
	got, err := EmbedOnce(context.Background(), nil, u, "tok", "embed", "x")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []float32{1, 2}) {
		t.Fatalf("got %v", got)
	}
}

// extractStub serves a chat stand-in that replies with reply and records the
// last request body.
func extractStub(t *testing.T, reply string, body *map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body != nil {
			var m map[string]any
			if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
				t.Error(err)
			}
			*body = m
		}
		out, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": reply}}}})
		_, _ = w.Write(out)
	}))
	t.Cleanup(srv.Close)
	return srv
}

var extractNow = time.Date(2026, 11, 29, 15, 4, 5, 0, time.UTC)

func runExtract(t *testing.T, srv *httptest.Server, q string) (*DateRange, string, bool) {
	t.Helper()
	return ExtractDateRange(context.Background(), srv.Client(), srv.URL, "tok", "m", q, extractNow)
}

func TestExtractNullForNoTimeWindow(t *testing.T) {
	var body map[string]any
	srv := extractStub(t, `{"from":null,"to":null}`, &body)
	rng, label, failed := runExtract(t, srv, "summary of notes where JWT is mentioned")
	if rng != nil || label != "" || failed {
		t.Fatalf("got %+v %q failed=%v, want nil, empty, false", rng, label, failed)
	}
	if temp, ok := body["temperature"].(float64); !ok || temp != 0 {
		t.Fatalf("temperature = %v (present=%v), want 0", body["temperature"], ok)
	}
	msgs, _ := body["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages = %v", body["messages"])
	}
	sys, _ := msgs[0].(map[string]any)
	if sys["role"] != "system" || !strings.Contains(sys["content"].(string), "2026-11-29") {
		t.Fatalf("system message = %v", sys)
	}
	usr, _ := msgs[1].(map[string]any)
	if usr["role"] != "user" || usr["content"] != "summary of notes where JWT is mentioned" {
		t.Fatalf("user message = %v", usr)
	}
}

func TestExtractTwoSided(t *testing.T) {
	srv := extractStub(t, `{"from":"2026-11-17","to":"2026-11-23"}`, nil)
	rng, label, failed := runExtract(t, srv, "last week")
	if rng == nil || *rng != (DateRange{From: "2026-11-17", To: "2026-11-23"}) || label != "2026-11-17..2026-11-23" || failed {
		t.Fatalf("got %+v %q failed=%v", rng, label, failed)
	}
}

func TestExtractOneSidedFilled(t *testing.T) {
	srv := extractStub(t, `{"from":"2026-10-01","to":null}`, nil)
	rng, label, failed := runExtract(t, srv, "since October")
	if rng == nil || *rng != (DateRange{From: "2026-10-01", To: "9999-12-31"}) || label != "from 2026-10-01 onward" || failed {
		t.Fatalf("got %+v %q failed=%v", rng, label, failed)
	}
	srv = extractStub(t, `{"from":null,"to":"2026-09-30"}`, nil)
	rng, label, failed = runExtract(t, srv, "before October")
	if rng == nil || *rng != (DateRange{From: "1970-01-01", To: "2026-09-30"}) || label != "up to 2026-09-30" || failed {
		t.Fatalf("got %+v %q failed=%v", rng, label, failed)
	}
}

func TestExtractFailureIsDistinct(t *testing.T) {
	for _, reply := range []string{
		`not json at all`,
		`{"from":"nope"}`,
		`{"from":"2026-12-01","to":"2026-01-01"}`,
		`{"from":"2026-11-01","to":"2026-12-05"}`,
		`{"from":"1969-12-31","to":"2026-01-01"}`,
		`{"from":123}`,
	} {
		srv := extractStub(t, reply, nil)
		if rng, label, failed := runExtract(t, srv, "q"); rng != nil || label != "" || !failed {
			t.Errorf("reply %q: got %+v %q failed=%v, want nil, empty, true", reply, rng, label, failed)
		}
	}
	// Transport failure is also a failure.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	if rng, label, failed := runExtract(t, srv, "q"); rng != nil || label != "" || !failed {
		t.Errorf("500: got %+v %q failed=%v", rng, label, failed)
	}
}

func TestExtractBareNullIsNoWindow(t *testing.T) {
	srv := extractStub(t, "null", nil)
	rng, label, failed := runExtract(t, srv, "summary of notes where JWT is mentioned")
	if rng != nil || label != "" || failed {
		t.Fatalf("got %+v %q failed=%v, want nil, empty, false", rng, label, failed)
	}
}

func TestExtractWrongType(t *testing.T) {
	srv := extractStub(t, `{"from":123}`, nil)
	if rng, _, failed := runExtract(t, srv, "q"); rng != nil || !failed {
		t.Fatalf("got %+v failed=%v, want nil, true", rng, failed)
	}
}

func TestExtractFencedReplyParses(t *testing.T) {
	srv := extractStub(t, "```json\n{\"from\":\"2026-11-17\",\"to\":\"2026-11-23\"}\n```", nil)
	rng, _, failed := runExtract(t, srv, "last week")
	if rng == nil || *rng != (DateRange{From: "2026-11-17", To: "2026-11-23"}) || failed {
		t.Fatalf("got %+v failed=%v", rng, failed)
	}
}

func TestExtractBoundEqualsTodayInclusive(t *testing.T) {
	srv := extractStub(t, `{"from":"2026-11-01","to":"2026-11-29"}`, nil)
	rng, label, failed := runExtract(t, srv, "this month")
	if rng == nil || *rng != (DateRange{From: "2026-11-01", To: "2026-11-29"}) || label != "2026-11-01..2026-11-29" || failed {
		t.Fatalf("got %+v %q failed=%v", rng, label, failed)
	}
}

func TestDisclosure(t *testing.T) {
	rng := &DateRange{From: "2026-11-17", To: "2026-11-23"}
	for _, tc := range []struct {
		name            string
		rng             *DateRange
		applied, failed bool
		label, want     string
	}{
		{"failed", nil, false, true, "", "Could not read a date range from the question; searched all dates."},
		{"no window", nil, false, false, "", "Searched all dates."},
		{"unavailable", rng, false, false, "x", "Date filtering is unavailable on this store; searched all dates."},
		{"applied", rng, true, false, "2026-11-17..2026-11-23", "Searched 2026-11-17..2026-11-23; undated notes excluded."},
	} {
		if got := Disclosure(tc.rng, tc.applied, tc.failed, tc.label); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
