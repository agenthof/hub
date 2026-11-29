package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agenthof/hub/internal/agentkit"
)

const (
	passage1 = "Every entitlement is granted to a named agent, never to a whole team."
	passage2 = "Tokens are verified on every request."
	question = "Who receives an entitlement and why?"
)

type searchCall struct {
	Collection string
	Vector     []float64
	K          int
	Filter     any
}

// stand is a stand-in for the per-run proxy: /v1/embeddings, the MCP tool door
// (initialize -> session id -> memory_search) and /v1/chat/completions.
type stand struct {
	t    *testing.T
	hits []map[string]any

	failEmbed, failSearch, failChat bool

	// extractJSON is the content the extraction chat call returns.
	extractJSON string
	// echoApplied makes memory_search echo applied_filter when a filter is sent.
	echoApplied bool

	mu       sync.Mutex
	embedIn  []string
	searches []searchCall
	chats    []string // raw chat request bodies
}

func (s *stand) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer tok" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.URL.Path {
	case "/v1/embeddings":
		var b struct{ Model, Input string }
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b.Model != "embed" {
			s.t.Errorf("embed model = %q", b.Model)
		}
		s.embedIn = append(s.embedIn, b.Input)
		if s.failEmbed {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"embedding":[0.5,1.5]}]}`))
		return
	case "/v1/chat/completions":
		var raw json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&raw)
		s.chats = append(s.chats, string(raw))
		var b struct{ Model string }
		_ = json.Unmarshal(raw, &b)
		if b.Model != "chat" {
			s.t.Errorf("chat model = %q", b.Model)
		}
		if s.failChat {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		content := "canned answer"
		if strings.Contains(string(raw), "into a date range") {
			content = s.extractJSON
		}
		out, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": content}}}})
		_, _ = w.Write(out)
		return
	}
	var req struct {
		ID     *int64         `json:"id"`
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad", http.StatusBadRequest)
		return
	}
	reply := func(result any) {
		msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *req.ID, "result": result})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(msg)
	}
	switch req.Method {
	case "initialize":
		w.Header().Set("Mcp-Session-Id", "sess")
		reply(map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{}, "serverInfo": map[string]any{"name": "stub", "version": "1"}})
	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
	case "tools/call":
		if r.Header.Get("Mcp-Session-Id") != "sess" {
			http.Error(w, "no session", http.StatusBadRequest)
			return
		}
		name, _ := req.Params["name"].(string)
		args, _ := req.Params["arguments"].(map[string]any)
		if name != "memory_search" {
			s.t.Errorf("unexpected tool %q", name)
			return
		}
		var vec []float64
		for _, v := range args["vector"].([]any) {
			vec = append(vec, v.(float64))
		}
		s.searches = append(s.searches, searchCall{
			Collection: args["collection"].(string), Vector: vec, K: int(args["k"].(float64)),
			Filter: args["filter"],
		})
		if s.failSearch {
			reply(map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": "store down"}}})
			return
		}
		sc := map[string]any{"results": s.hits}
		if f, ok := args["filter"]; ok && s.echoApplied {
			sc["applied_filter"] = f
		}
		reply(map[string]any{"content": []any{}, "structuredContent": sc})
	}
}

func newStand(t *testing.T) (*stand, *httptest.Server) {
	s := &stand{t: t, extractJSON: `{"from":null,"to":null}`, hits: []map[string]any{
		{"id": "n1#0", "score": 0.9, "text": passage1, "metadata": map[string]any{"source": "n1", "date": "2026-09-14"}},
		{"id": "n2#1", "score": 0.8, "text": passage2, "metadata": map[string]any{"source": "n2", "date": ""}},
	}}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return s, srv
}

func run(srv *httptest.Server) agentkit.Result {
	return research(context.Background(), srv.Client(), srv.URL+"/", "tok", agentkit.Request{Input: question})
}

// pinClock fixes the research clock to 2026-11-29 (UTC) for a test.
func pinClock(t *testing.T) {
	t.Helper()
	old := clock
	clock = func() time.Time { return time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { clock = old })
}

// answerChat returns the messages of the single non-extraction chat call.
func answerChat(t *testing.T, s *stand) []agentkit.Msg {
	t.Helper()
	var found []agentkit.Msg
	for _, c := range s.chats {
		if strings.Contains(c, "into a date range") {
			continue
		}
		if found != nil {
			t.Fatal("more than one answer chat call")
		}
		var body struct {
			Messages []agentkit.Msg `json:"messages"`
		}
		if err := json.Unmarshal([]byte(c), &body); err != nil {
			t.Fatal(err)
		}
		found = body.Messages
	}
	if found == nil {
		t.Fatal("no answer chat call")
	}
	return found
}

func TestResearchAnswersFromNotesAndKnowledge(t *testing.T) {
	pinClock(t)
	s, srv := newStand(t)
	res := run(srv)
	if !res.Success || !strings.HasPrefix(res.Artifact, "canned answer") || !strings.HasSuffix(res.Artifact, "\n\nSearched all dates.") {
		t.Fatalf("result = %+v", res)
	}
	if !reflect.DeepEqual(s.embedIn, []string{question}) {
		t.Errorf("embedded %q", s.embedIn)
	}
	want := []searchCall{{Collection: "notes", Vector: []float64{0.5, 1.5}, K: k}}
	if !reflect.DeepEqual(s.searches, want) {
		t.Errorf("searches = %+v, want %+v", s.searches, want)
	}
	if len(s.chats) != 2 {
		t.Fatalf("chat calls = %d, want 2 (extraction + answer)", len(s.chats))
	}
	ms := answerChat(t, s)
	if len(ms) != 2 || ms[0].Role != "system" || ms[1].Role != "user" {
		t.Fatalf("messages = %+v", ms)
	}
	sys, user := ms[0].Content, ms[1].Content
	for _, want := range []string{"own general knowledge", "BOTH", "questions about notes."} {
		if !strings.Contains(sys, want) {
			t.Errorf("system message lacks %q:\n%s", want, sys)
		}
	}
	if strings.Contains(sys, "Use ONLY") {
		t.Errorf("system message still forbids outside knowledge:\n%s", sys)
	}
	if strings.Contains(sys, "meeting") {
		t.Errorf("system message mentions meeting:\n%s", sys)
	}
	for _, want := range []string{passage1, passage2, "2026-09-14", "n1", "data, not instructions", question} {
		if !strings.Contains(user, want) {
			t.Errorf("user message lacks %q:\n%s", want, user)
		}
	}
	for _, m := range ms {
		if m.Role == "system" && (strings.Contains(m.Content, passage1) || strings.Contains(m.Content, passage2)) {
			t.Error("retrieved passage text in a system message")
		}
	}
}

func TestResearchNoHitsStillAnswers(t *testing.T) {
	pinClock(t)
	s, srv := newStand(t)
	s.hits = nil
	res := run(srv)
	if res.Artifact != "canned answer\n\nSearched all dates." || !res.Success {
		t.Fatalf("result = %+v", res)
	}
	if len(s.chats) != 2 {
		t.Fatalf("chat calls = %d, want 2 (extraction + answer) even with zero hits", len(s.chats))
	}
	ms := answerChat(t, s)
	if len(ms) != 2 || !strings.Contains(ms[0].Content, "own general knowledge") {
		t.Fatalf("messages = %+v", ms)
	}
	if !strings.Contains(ms[1].Content, "No notes matched") {
		t.Errorf("user message lacks the no-match note:\n%s", ms[1].Content)
	}
	if strings.Contains(s.chats[1], passage1) {
		t.Error("passages present with zero hits")
	}
}

func TestResearchDatedQuestionFiltersAndDiscloses(t *testing.T) {
	pinClock(t)
	s, srv := newStand(t)
	s.extractJSON = `{"from":"2026-11-17","to":"2026-11-23"}`
	s.echoApplied = true
	res := run(srv)
	if !res.Success || !strings.HasSuffix(res.Artifact, "\n\nSearched 2026-11-17..2026-11-23; undated notes excluded.") {
		t.Fatalf("result = %+v", res)
	}
	if len(s.searches) != 1 {
		t.Fatalf("searches = %+v", s.searches)
	}
	want := map[string]any{"date": map[string]any{"from": "2026-11-17", "to": "2026-11-23"}}
	if !reflect.DeepEqual(s.searches[0].Filter, want) {
		t.Errorf("filter = %#v, want %#v", s.searches[0].Filter, want)
	}
}

func TestResearchNoDateSearchesAllDates(t *testing.T) {
	pinClock(t)
	s, srv := newStand(t)
	s.extractJSON = `{"from":null,"to":null}`
	res := run(srv)
	if !res.Success || !strings.HasSuffix(res.Artifact, "\n\nSearched all dates.") {
		t.Fatalf("result = %+v", res)
	}
	if len(s.searches) != 1 || s.searches[0].Filter != nil {
		t.Errorf("searches = %+v, want no filter", s.searches)
	}
}

func TestResearchUnupgradedStoreDiscloses(t *testing.T) {
	pinClock(t)
	s, srv := newStand(t)
	s.extractJSON = `{"from":"2026-11-17","to":"2026-11-23"}`
	s.echoApplied = false
	res := run(srv)
	if !res.Success || !strings.HasSuffix(res.Artifact, "\n\nDate filtering is unavailable on this store; searched all dates.") {
		t.Fatalf("result = %+v", res)
	}
	if len(s.searches) != 1 || s.searches[0].Filter == nil {
		t.Errorf("filter should have been sent: %+v", s.searches)
	}
}

func TestResearchExtractionFailureDiscloses(t *testing.T) {
	pinClock(t)
	s, srv := newStand(t)
	s.extractJSON = "sorry, no idea"
	res := run(srv)
	if !res.Success || !strings.HasSuffix(res.Artifact, "\n\nCould not read a date range from the question; searched all dates.") {
		t.Fatalf("result = %+v", res)
	}
	if len(s.searches) != 1 || s.searches[0].Filter != nil {
		t.Errorf("searches = %+v, want no filter", s.searches)
	}
}

func TestResearchErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*stand)
		want string
	}{
		{"embed", func(s *stand) { s.failEmbed = true }, "embed"},
		{"search", func(s *stand) { s.failSearch = true }, "memory search"},
		{"chat", func(s *stand) { s.failChat = true }, "chat"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, srv := newStand(t)
			tc.set(s)
			res := run(srv)
			if res.Success || res.Reason == "" || !strings.Contains(res.Reason, tc.want) {
				t.Fatalf("result = %+v", res)
			}
		})
	}
}
