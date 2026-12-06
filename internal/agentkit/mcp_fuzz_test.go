package agentkit

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

// FuzzReadSSEResult feeds arbitrary bytes to the SSE reader through the same
// io.LimitReader the production call site uses. The total accumulated output
// is bounded by that call-site LimitReader, not inside readSSEResult, so an
// unbounded direct reader is not a production path and is not fuzzed.
func FuzzReadSSEResult(f *testing.F) {
	f.Add([]byte("data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n\n"), int64(1))
	f.Add([]byte(""), int64(1))
	f.Add([]byte("data: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{}}\n\n"), int64(1))
	f.Add([]byte("event: message\nid: 7\n\n"), int64(1))
	f.Add([]byte(strings.Repeat("data: x\n", 5000)), int64(1))
	f.Add([]byte("data: {\"id\":1,\r\ndata: \"result\":{}}\r\n\r\n"), int64(1))
	f.Add([]byte("data:{\"id\":1,\"method\":\"ping\"}\n\ndata:{\"id\":1,\"result\":1}"), int64(1))

	f.Fuzz(func(t *testing.T, data []byte, id int64) {
		msg, err := readSSEResult(io.LimitReader(bytes.NewReader(data), maxResponseBytes), id)
		if err != nil {
			if msg != nil {
				t.Fatalf("error %v returned with non-nil message", err)
			}
			return
		}
		if msg == nil {
			t.Fatal("nil error but nil message")
		}
		if msg.Method != "" {
			t.Fatalf("accepted a message with method %q", msg.Method)
		}
		if msg.ID == nil {
			t.Fatal("accepted a message without an id")
		}
		var got int64
		if err := json.Unmarshal(*msg.ID, &got); err != nil {
			t.Fatalf("accepted id %s does not decode as int64: %v", *msg.ID, err)
		}
		if got != id {
			t.Fatalf("accepted id %d, requested %d", got, id)
		}
	})
}
