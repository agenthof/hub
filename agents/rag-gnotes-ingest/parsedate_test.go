package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestParseDateLayouts pins the deterministic superset parser against the
// legacy header and Gemini's real body layouts, plus the negatives (prose
// dates, a legacy header off line 1, an invalid date, the scan-window bound).
func TestParseDateLayouts(t *testing.T) {
	for _, c := range []struct{ name, body, want string }{
		{"legacy", "Meeting notes - 2026-03-04\nx", "2026-03-04"},
		{"title-first", "Weekly Platform Sync\n\nOct 1, 2026\nDana Rivera", "2026-10-01"},
		{"document-first", "document:\nDec 15, 2026\nTitle\nInvited Dana", "2026-12-15"},
		{"full-month", "Title\nJanuary 2, 2026\nAttendees", "2026-01-02"},
		{"undated", "No date here\n\nbody only", ""},
		{"prose-date-not-a-header", "Someone recalled it was June 3, 2025 that week.", ""},
		{"legacy-not-on-line-1", "Intro\nMeeting notes - 2026-03-04", ""},
		{"invalid-legacy-date", "Meeting notes - 2026-13-45\n\nx", ""},
		{"date-on-last-window-line", "l1\nl2\nl3\nl4\nl5\nl6\nl7\nOct 1, 2026", "2026-10-01"},
		{"date-beyond-scan-window", "l1\nl2\nl3\nl4\nl5\nl6\nl7\nl8\nOct 1, 2026", ""},
	} {
		if got := parseDate(c.body); got != c.want {
			t.Errorf("%s: parseDate = %q, want %q", c.name, got, c.want)
		}
	}
}

// TestMaxChunkFitsEmbedWindow guards against a chunk size that would be
// silently truncated at the embed model's 2048-token cap: 4096 bytes is
// 2048 tokens at a pathological 2 bytes/token, so maxChunk must stay below it.
func TestMaxChunkFitsEmbedWindow(t *testing.T) {
	if maxChunk > 4096 {
		t.Fatalf("maxChunk = %d, must be <= 4096 to stay under the 2048-token embed cap", maxChunk)
	}
}

// TestParseDateOverRealFolder is the pre-tag gate: set RAG_NOTES_DIR to a real
// notes folder and it reports dated/undated counts only (no content), using the
// real parseDate and the same regular-non-dot-file filter as the folder provider.
func TestParseDateOverRealFolder(t *testing.T) {
	dir := os.Getenv("RAG_NOTES_DIR")
	if dir == "" {
		t.Skip("set RAG_NOTES_DIR to report dated/undated counts over a real folder")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	dated, undated := 0, 0
	for _, e := range entries {
		if e.IsDir() || !e.Type().IsRegular() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		if parseDate(string(b)) != "" {
			dated++
		} else {
			undated++
		}
	}
	t.Logf("RAG_NOTES_DIR: %d dated, %d undated (counts only)", dated, undated)
}
