// Command fakemodel is a stand-in for the Anthropic Messages API, for branch previews only.
//
// A preview runs Doot on a CI machine with no real model key. This program lets the real
// answering loop run anyway: it asks to list the notes, then to read the first one, then
// replies with a short canned answer that quotes the note. It is clearly labelled as a
// stand-in in its answer, never calls anything, and refuses to listen beyond loopback.
// It is built only by the preview workflow and is not part of the Doot image.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:9100", "address to listen on (loopback only)")
	flag.Parse()
	if err := checkLoopback(*addr); err != nil {
		log.Fatal(err)
	}
	log.Printf("stand-in model listening on %s", *addr)
	log.Fatal((&http.Server{Addr: *addr, Handler: handler()}).ListenAndServe())
}

// checkLoopback refuses any address that is not this machine.
func checkLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("bad address %q: %w", addr, err)
	}
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return errors.New("the stand-in model only listens on loopback")
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
}

type message struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

func handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/messages", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		var req struct {
			Messages []message `json:"messages"`
		}
		if json.Unmarshal(body, &req) != nil || len(req.Messages) == 0 {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		writeMessage(w, next(req.Messages))
	})
	return mux
}

// toolResultText returns the text of the tool result in the latest user message, if any.
func toolResultText(msgs []message) (string, bool) {
	last := msgs[len(msgs)-1]
	var blocks []block
	if json.Unmarshal(last.Content, &blocks) != nil {
		return "", false
	}
	for _, b := range blocks {
		if b.Type != "tool_result" {
			continue
		}
		var s string
		if json.Unmarshal(b.Content, &s) == nil {
			return s, true
		}
		var parts []block
		if json.Unmarshal(b.Content, &parts) == nil {
			var sb strings.Builder
			for _, p := range parts {
				sb.WriteString(p.Text)
			}
			return sb.String(), true
		}
		return "", true
	}
	return "", false
}

// next decides the reply from where the conversation has got to: first list the notes, then
// read the first one, then answer.
func next(msgs []message) []map[string]any {
	text, isResult := toolResultText(msgs)
	if !isResult {
		return []map[string]any{toolUse("toolu_list", "list_notes", map[string]any{})}
	}
	var listing struct {
		Paths []string `json:"paths"`
	}
	if json.Unmarshal([]byte(text), &listing) == nil && listing.Paths != nil {
		if len(listing.Paths) == 0 {
			return []map[string]any{{"type": "text", "text": "There are no notes in this topic."}}
		}
		return []map[string]any{toolUse("toolu_read", "read_note", map[string]any{"path": listing.Paths[0]})}
	}
	var note struct {
		Path string `json:"path"`
		Body string `json:"body"`
	}
	if json.Unmarshal([]byte(text), &note) == nil && note.Path != "" {
		excerpt := strings.Join(strings.Fields(note.Body), " ")
		if r := []rune(excerpt); len(r) > 220 {
			excerpt = string(r[:220]) + "..."
		}
		return []map[string]any{{"type": "text", "text": fmt.Sprintf(
			"This is a preview answer from a stand-in model, not a real AI. It read %s, which says: %s", note.Path, excerpt)}}
	}
	return []map[string]any{{"type": "text", "text": "This is a stand-in model; it could not read the notes."}}
}

func toolUse(id, name string, input map[string]any) map[string]any {
	return map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}
}

func writeMessage(w http.ResponseWriter, content []map[string]any) {
	stop := "end_turn"
	if len(content) > 0 && content[0]["type"] == "tool_use" {
		stop = "tool_use"
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": "msg_standin", "type": "message", "role": "assistant", "model": "stand-in",
		"content": content, "stop_reason": stop, "stop_sequence": nil,
		"usage": map[string]any{"input_tokens": 1, "output_tokens": 1},
	})
}
