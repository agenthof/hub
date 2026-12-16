// Command rag-gnotes-ingest indexes meeting notes into the governed memory store. It
// searches the Drive tool door, reads each note, splits it into chunks that
// never cut a sentence, embeds every chunk through the embeddings door and
// upserts it into the memory store. It makes no chat call.
package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/agenthof/hub/internal/agentkit"
)

const (
	// collection is the single memory collection shared by every rag agent.
	collection = "notes"
	// embedModel is the logical embedding model the operator maps to a real one.
	embedModel = "embed"
	// driveQuery is the Drive search query; empty indexes every note the provider returns.
	driveQuery = ""
	// maxChunk caps a chunk's size in bytes, under nomic-embed-text's 2048-token
	// cap (~3.6 bytes/token on dense notes; 4096 B is the floor at 2 bytes/token).
	maxChunk = 4000
	// headerPrefix starts a legacy note's first line: "Meeting notes - YYYY-MM-DD".
	headerPrefix = "Meeting notes - "
	// dateScanLines is how many header lines are scanned for a "Mon D, YYYY" date.
	dateScanLines = 8
)

// parseDate returns the ISO (YYYY-MM-DD) meeting date from a note's header, or
// "" when none parses (an undated note). It accepts, in order: the legacy
// first-line "Meeting notes - YYYY-MM-DD"; a whole-line "Mon D, YYYY" (Gemini's
// abbreviated form, or a full month name defensively) within the first
// dateScanLines lines. A date in prose is not a whole line, so it is ignored.
func parseDate(body string) string {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	if len(lines) > 0 {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(lines[0]), headerPrefix); ok {
			rest = strings.TrimSpace(rest)
			if _, err := time.Parse("2006-01-02", rest); err == nil {
				return rest
			}
		}
	}
	n := dateScanLines
	if len(lines) < n {
		n = len(lines)
	}
	for i := 0; i < n; i++ {
		ln := strings.TrimSpace(lines[i])
		if ln == "" {
			continue
		}
		for _, layout := range []string{"Jan 2, 2006", "January 2, 2006"} {
			if t, err := time.Parse(layout, ln); err == nil {
				return t.Format("2006-01-02")
			}
		}
	}
	return ""
}

// chunk splits body on blank-line (paragraph) boundaries, one chunk per
// paragraph. A paragraph longer than max is split on sentence boundaries, so a
// sentence is never cut; only a single sentence longer than max is split, at
// whitespace, as a last resort. Empty chunks are dropped.
func chunk(body string, max int) []string {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	var out []string
	for _, para := range strings.Split(body, "\n\n") {
		para = strings.TrimSpace(para)
		if para == "" {
			continue
		}
		if len(para) <= max {
			out = append(out, para)
			continue
		}
		out = append(out, packSentences(para, max)...)
	}
	return out
}

// packSentences greedily packs whole sentences into chunks of at most max bytes.
func packSentences(para string, max int) []string {
	var out []string
	var cur string
	flush := func() {
		if cur != "" {
			out = append(out, cur)
			cur = ""
		}
	}
	for _, s := range sentences(para) {
		if len(s) > max {
			flush()
			out = append(out, splitWords(s, max)...)
			continue
		}
		if cur != "" && len(cur)+1+len(s) > max {
			flush()
		}
		if cur == "" {
			cur = s
		} else {
			cur += " " + s
		}
	}
	flush()
	return out
}

// sentences splits text after ". ", "! ", "? " or a newline.
func sentences(text string) []string {
	var out []string
	start := 0
	for i := 0; i < len(text); i++ {
		c := text[i]
		end := false
		switch c {
		case '.', '!', '?':
			end = i+1 == len(text) || text[i+1] == ' ' || text[i+1] == '\n'
		case '\n':
			end = true
		}
		if end {
			if s := strings.TrimSpace(text[start : i+1]); s != "" {
				out = append(out, s)
			}
			start = i + 1
		}
	}
	if s := strings.TrimSpace(text[start:]); s != "" {
		out = append(out, s)
	}
	return out
}

// splitWords splits one over-long sentence at whitespace into pieces of at
// most max bytes (a word longer than max is cut at max).
func splitWords(s string, max int) []string {
	var out []string
	var cur string
	for _, w := range strings.Fields(s) {
		for len(w) > max {
			if cur != "" {
				out = append(out, cur)
				cur = ""
			}
			out = append(out, w[:max])
			w = w[max:]
		}
		if cur != "" && len(cur)+1+len(w) > max {
			out = append(out, cur)
			cur = ""
		}
		if cur == "" {
			cur = w
		} else {
			cur += " " + w
		}
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

// truncate returns s cut to at most n bytes.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// ingest indexes every note the Drive query finds and reports
// "indexed N chunks (M undated, K skipped)". N counts chunks upserted across all
// notes; M counts CHUNKS (not notes) whose note has no parseable date; K counts
// notes skipped because they were unreadable or had no content. Embed and upsert
// failures still abort the run. It is separate
// from the Serve callback so tests can drive it against a stand-in proxy.
func ingest(ctx context.Context, client *http.Client, proxyURL, runToken string, _ agentkit.Request) agentkit.Result {
	fail := func(format string, a ...any) agentkit.Result {
		return agentkit.Result{Success: false, Reason: fmt.Sprintf(format, a...)}
	}
	tc := agentkit.NewToolClient(client, proxyURL, runToken)
	hits, err := tc.DriveSearch(ctx, driveQuery)
	if err != nil {
		return fail("drive search: %v", err)
	}
	total, undated, skipped := 0, 0, 0
	for _, hit := range hits {
		body, err := tc.DriveRead(ctx, hit.ID)
		if err != nil {
			if ctx.Err() != nil {
				return fail("ingest cancelled reading %s: %v", hit.ID, ctx.Err())
			}
			fmt.Fprintf(os.Stderr, "rag-gnotes-ingest: skipped %s: unreadable: %q\n", hit.ID, truncate(err.Error(), 200))
			skipped++
			continue
		}
		chunks := chunk(body, maxChunk)
		if len(chunks) == 0 {
			fmt.Fprintf(os.Stderr, "rag-gnotes-ingest: skipped %s: no indexable content\n", hit.ID)
			skipped++
			continue
		}
		date := parseDate(body)
		for i, text := range chunks {
			vec, err := agentkit.EmbedOnce(ctx, client, proxyURL, runToken, embedModel, text)
			if err != nil {
				return fail("embed %s#%d: %v", hit.ID, i, err)
			}
			id := fmt.Sprintf("%s#%d", hit.ID, i)
			md := map[string]any{"source": hit.ID, "chunk_index": i}
			if date != "" {
				md["date"] = date
			}
			if _, err := tc.MemoryUpsert(ctx, collection, id, text, vec, md); err != nil {
				return fail("upsert %s: %v", id, err)
			}
			total++
			if date == "" {
				undated++
			}
		}
	}
	if len(hits) > 0 && total == 0 {
		return fail("no note could be indexed (%d skipped)", skipped)
	}
	return agentkit.Result{Artifact: fmt.Sprintf("indexed %d chunks (%d undated, %d skipped)", total, undated, skipped), Success: true}
}

func main() {
	socket := flag.String("socket", "", "unix socket path to serve on")
	flag.Parse()
	if *socket == "" {
		fmt.Fprintln(os.Stderr, "rag-gnotes-ingest: -socket is required")
		os.Exit(2)
	}
	err := agentkit.Serve(*socket, func(ctx context.Context, proxyURL, runToken string, req agentkit.Request) agentkit.Result {
		return ingest(ctx, http.DefaultClient, proxyURL, runToken, req)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "rag-gnotes-ingest:", err)
		os.Exit(1)
	}
}
