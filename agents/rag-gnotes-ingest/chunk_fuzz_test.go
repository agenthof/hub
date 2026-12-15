package main

import (
	"strings"
	"testing"
	"time"
)

// FuzzChunk checks that no chunk ever exceeds the byte budget, whatever the
// document text.
func FuzzChunk(f *testing.F) {
	f.Add("A normal paragraph. It has two sentences.\n\nSecond paragraph here.", 40)
	f.Add("", 10)
	f.Add(strings.Repeat("x", 300), 7) // one token far longer than the budget
	f.Add("a\n\n\n\nb\n\n\n\n\n\nc\r\n\r\nd", 3)
	f.Add("one. two! three? four\nfive", 5)
	f.Fuzz(func(t *testing.T, body string, max int) {
		max = 1 + (max & 0x3ff) // a 0 budget would loop forever in splitWords
		for i, c := range chunk(body, max) {
			if len(c) > max {
				t.Fatalf("chunk %d is %d bytes, over budget %d: %q", i, len(c), max, c)
			}
			if c == "" || c != strings.TrimSpace(c) {
				t.Fatalf("chunk %d is empty or untrimmed: %q", i, c)
			}
		}
	})
}

// FuzzSentences checks the segments are non-empty, trimmed, and cover the
// input's non-whitespace content in order.
func FuzzSentences(f *testing.F) {
	f.Add("First one. Second one! Third? Fourth\nFifth")
	f.Add("")
	f.Add("   \n\t \n  ")
	f.Add("no terminal punctuation here")
	f.Add("e.g. a.b. c.\n\n?!")
	f.Add("\xc2\n\x85")
	f.Add("a\xc2\n\xa0b")
	f.Add("\xe2\x80\n\x80")
	f.Fuzz(func(t *testing.T, text string) {
		segs := sentences(text)
		pos := 0
		var joined strings.Builder
		for i, s := range segs {
			if s == "" || s != strings.TrimSpace(s) {
				t.Fatalf("segment %d is empty or untrimmed: %q", i, s)
			}
			j := strings.Index(text[pos:], s)
			if j < 0 {
				t.Fatalf("segment %d %q not found in order in input", i, s)
			}
			pos += j + len(s)
			joined.WriteString(s)
			joined.WriteByte(' ') // keep fused invalid-UTF-8 fragments from forming a space rune
		}
		want := strings.Join(strings.Fields(text), "")
		got := strings.Join(strings.Fields(joined.String()), "")
		if got != want {
			t.Fatalf("segments lose or reorder content: got %q want %q", got, want)
		}
	})
}

// isValidDate independently checks for exactly YYYY-MM-DD with a real date.
func isValidDate(s string) bool {
	if len(s) != 10 || s[4] != '-' || s[7] != '-' {
		return false
	}
	n := func(a, b int) (int, bool) {
		v := 0
		for _, c := range []byte(s[a:b]) {
			if c < '0' || c > '9' {
				return 0, false
			}
			v = v*10 + int(c-'0')
		}
		return v, true
	}
	y, ok1 := n(0, 4)
	m, ok2 := n(5, 7)
	d, ok3 := n(8, 10)
	if !ok1 || !ok2 || !ok3 || m < 1 || m > 12 || d < 1 {
		return false
	}
	dt := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	return dt.Day() == d && int(dt.Month()) == m
}

// FuzzParseDate checks the two invariants the superset parser must hold: the
// result is empty or a valid ISO date, and when line 1 is the legacy header
// with a valid date, that date is returned unchanged (backwards-compat). The
// exact behaviour on the Gemini body layouts is pinned by TestParseDateLayouts.
func FuzzParseDate(f *testing.F) {
	f.Add("Meeting notes - 2026-03-04\nbody text")
	f.Add("")
	f.Add("Meeting notes - 2026-13-40\nbody")
	f.Add("Intro\nMeeting notes - 2026-03-04")
	f.Add("  Meeting notes -   2026-02-29  \nx")
	f.Add("Weekly Platform Sync\n\nOct 1, 2026\nDana Rivera")
	f.Add("document:\nDec 15, 2026\nTitle\nInvited Dana")
	f.Add("No date here\n\nbody only")
	f.Add("mentions March 3, 2025 mid-sentence only")
	f.Fuzz(func(t *testing.T, body string) {
		got := parseDate(body)
		if got != "" && !isValidDate(got) {
			t.Fatalf("parseDate(%q) = %q: not empty and not a valid ISO date", body, got)
		}
		first, _, _ := strings.Cut(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
		if rest, ok := strings.CutPrefix(strings.TrimSpace(first), headerPrefix); ok {
			rest = strings.TrimSpace(rest)
			if isValidDate(rest) && got != rest {
				t.Fatalf("legacy header not preserved: parseDate(%q) = %q, want %q", body, got, rest)
			}
		}
	})
}
