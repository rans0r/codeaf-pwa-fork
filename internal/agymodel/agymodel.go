// Package agymodel lets the person's own Antigravity CLI (`agy`) answer as a
// model service, on the person's own Google sign-in, the way internal/claudemodel
// does for the Claude seat.
//
// IT IS A TRANSPORT. The provider client speaks OpenAI chat completions to
// whatever service a seat is on; for Antigravity the http.Client it is handed
// answers `/models` from `agy models` and `/chat/completions` by running agy.
// No request leaves the machine except the ones agy itself makes.
//
// A REQUEST WITH NO TOOLS is one `agy -p` in plan mode: a title, a summary.
// A REQUEST WITH TOOLS is a turn of a conversation, answered by agy working in
// that conversation's folder with its own tools (turn.go). agy keeps the
// conversation under its own id, so each turn is one process that continues it.
package agymodel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Agent-Field/codeaf/internal/agyagent"
	"github.com/Agent-Field/codeaf/internal/catalog"
)

// ID is the service's id and the word its persisted row is written with.
const ID = "antigravity"

// Name is how every surface spells the service.
const Name = "Antigravity"

// Address is the service's address. Nothing is ever dialled there: the
// transport answers every request itself.
const Address = "http://antigravity.local/v1"

// Sentinel is the key the service's row carries. The sign-in is agy's own and
// codeaf never holds it.
const Sentinel = "antigravity"

// Preferred is the model a first connection seats new conversations on when
// the account lists it: the balanced tier of the newest family observed
// (2026-12-29). An account without it gets its first listed model instead.
const Preferred = "gemini-helium-medium"

// listingFresh is how long a listing is reused before agy is asked again.
// `agy models` asks Google's service and takes a few seconds.
const listingFresh = 10 * time.Minute

var listing struct {
	sync.Mutex
	rows []catalog.Model
	at   time.Time
}

// Models is the account's catalog as agy lists it, every row with tools among
// its parameters. agy says nothing of a model's window or price, so both are
// left unknown rather than guessed.
func Models(ctx context.Context) ([]catalog.Model, error) {
	listing.Lock()
	defer listing.Unlock()
	if len(listing.rows) > 0 && time.Since(listing.at) < listingFresh {
		return append([]catalog.Model(nil), listing.rows...), nil
	}
	listed, err := agyagent.Models(ctx)
	if err != nil {
		return nil, err
	}
	rows := make([]catalog.Model, 0, len(listed))
	for _, m := range listed {
		rows = append(rows, catalog.Model{
			ID: m.ID, Name: m.Name, PriceUnknown: true,
			Parameters: []string{"max_tokens", "temperature", "stop", "tools", "tool_choice"},
		})
	}
	listing.rows, listing.at = rows, time.Now()
	return append([]catalog.Model(nil), rows...), nil
}

// PreferredIn is the model a first connection seats new conversations on.
func PreferredIn(rows []catalog.Model) string {
	for _, m := range rows {
		if m.ID == Preferred {
			return m.ID
		}
	}
	if len(rows) > 0 {
		return rows[0].ID
	}
	return ""
}

// Client is the http.Client for Antigravity where no conversation folder is
// known: titles, summaries, catalog reads.
func Client() *http.Client { return ClientAt(Seat{}) }

// Seat is where a conversation's agy works and what it keeps.
type Seat struct {
	// Dir is the conversation's folder.
	Dir string
	// Kept is the file agy's conversation id is kept in, so the conversation
	// continues the same agy conversation after codeaf restarts; "" keeps
	// nothing.
	Kept string
}

// ClientAt is the client for a conversation seated as seat says.
func ClientAt(seat Seat) *http.Client {
	return &http.Client{Transport: transport{
		ask: agyagent.Once, run: agyagent.Run, list: Models, ready: installed,
		dir: seat.Dir, kept: seat.Kept,
	}}
}

// installed refuses a turn before its stream opens when agy is not here, so
// the refusal reads as a service that is down rather than as an answer.
func installed() error {
	_, err := agyagent.Binary()
	return err
}

type envKey struct{}

// WithEnv carries variables a request's turn wants in agy's environment, and
// so in every command it runs: the conversation's agent identity, as a
// command codeaf runs sees it. It rides the request for the reason
// claudemodel.WithEnv gives.
func WithEnv(ctx context.Context, env []string) context.Context {
	if len(env) == 0 {
		return ctx
	}
	return context.WithValue(ctx, envKey{}, env)
}

func envFrom(ctx context.Context) []string {
	env, _ := ctx.Value(envKey{}).([]string)
	return env
}

type transport struct {
	ask   func(context.Context, agyagent.Ask) (agyagent.Answer, error)
	run   func(context.Context, agyagent.Turn, func(agyagent.Event)) (agyagent.Answer, error)
	list  func(context.Context) ([]catalog.Model, error)
	ready func() error
	dir   string
	kept  string
}

func (t transport) RoundTrip(request *http.Request) (*http.Response, error) {
	path := strings.TrimRight(request.URL.Path, "/")
	switch {
	case strings.HasSuffix(path, "/models"):
		rows, err := t.list(request.Context())
		if err != nil {
			return jsonResponse(request, http.StatusServiceUnavailable, errorBody(err.Error()))
		}
		return jsonResponse(request, http.StatusOK, modelList(rows))
	case strings.HasSuffix(path, "/chat/completions") && request.Method == http.MethodPost:
		return t.complete(request)
	}
	return jsonResponse(request, http.StatusNotFound, errorBody("Antigravity answers chat completions and its model list only"))
}

type chatRequest struct {
	Model          string          `json:"model"`
	Stream         bool            `json:"stream"`
	Tools          json.RawMessage `json:"tools"`
	ToolChoice     json.RawMessage `json:"tool_choice"`
	PromptCacheKey string          `json:"prompt_cache_key"`
	Messages       []chatMessage   `json:"messages"`
}

type chatMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	ToolCalls  []toolCall      `json:"tool_calls,omitempty"`
}

type toolCall struct {
	ID string `json:"id"`
}

// requiredTool is the tool a request requires the answer to call, by name, with
// what it says it is for and its parameters' schema; ok is false when the
// request leaves the choice to the model.
func requiredTool(chat chatRequest) (name, description, schema string, ok bool) {
	var choice struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if json.Unmarshal(chat.ToolChoice, &choice) != nil || choice.Function.Name == "" {
		return "", "", "", false
	}
	var tools []struct {
		Function struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
		} `json:"function"`
	}
	if json.Unmarshal(chat.Tools, &tools) != nil {
		return "", "", "", false
	}
	for _, tool := range tools {
		if tool.Function.Name != choice.Function.Name {
			continue
		}
		var compact bytes.Buffer
		if json.Compact(&compact, tool.Function.Parameters) != nil || compact.Len() == 0 {
			return "", "", "", false
		}
		return tool.Function.Name, strings.TrimSpace(tool.Function.Description), compact.String(), true
	}
	return "", "", "", false
}

func (t transport) complete(request *http.Request) (*http.Response, error) {
	raw, err := io.ReadAll(request.Body)
	if err != nil {
		return nil, err
	}
	var chat chatRequest
	if err := json.Unmarshal(raw, &chat); err != nil {
		return jsonResponse(request, http.StatusBadRequest, errorBody("the request is not chat completions JSON"))
	}
	if tools := strings.TrimSpace(string(chat.Tools)); tools != "" && tools != "null" && tools != "[]" {
		conversation := strings.TrimSpace(chat.PromptCacheKey)
		if conversation == "" {
			conversation = strings.TrimSpace(request.Header.Get("X-Session-Affinity"))
		}
		return t.agentTurn(request, chat, conversation)
	}
	ask := compose(chat)
	answer, err := t.ask(request.Context(), ask)
	if err != nil {
		// A 503 READS AS "THIS SERVICE IS DOWN, TRY ANOTHER", which is the
		// truth of an agy that is signed out, out of quota or not installed.
		return jsonResponse(request, http.StatusServiceUnavailable, errorBody(err.Error()))
	}
	id := fmt.Sprintf("antigravity-%d", time.Now().UnixNano())
	usage := map[string]any{"prompt_tokens": answer.InputTokens, "completion_tokens": answer.OutputTokens, "total_tokens": answer.InputTokens + answer.OutputTokens}
	if chat.Stream {
		var b bytes.Buffer
		for _, chunk := range []map[string]any{
			{"id": id, "object": "chat.completion.chunk", "model": ask.Model, "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": answer.Text}}}},
			{"id": id, "object": "chat.completion.chunk", "model": ask.Model, "choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}, "usage": usage},
		} {
			line, _ := json.Marshal(chunk)
			b.WriteString("data: ")
			b.Write(line)
			b.WriteString("\n\n")
		}
		b.WriteString("data: [DONE]\n\n")
		return &http.Response{
			StatusCode: http.StatusOK, Status: "200 OK", Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
			Header: http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:   io.NopCloser(&b), ContentLength: int64(b.Len()), Request: request,
		}, nil
	}
	return jsonResponse(request, http.StatusOK, map[string]any{
		"id": id, "object": "chat.completion", "model": ask.Model, "usage": usage,
		"choices": []any{map[string]any{"index": 0, "finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": answer.Text}}},
	})
}

// compose turns a chat request into one prompt for agy: the system messages
// become its system text, and the rest is the conversation written out, ending
// on what the assistant is to answer.
func compose(chat chatRequest) agyagent.Ask {
	var system, turns []string
	for _, m := range chat.Messages {
		text := strings.TrimSpace(contentText(m.Content))
		if text == "" {
			continue
		}
		switch m.Role {
		case "system", "developer":
			system = append(system, text)
		case "assistant":
			turns = append(turns, "Assistant: "+text)
		case "tool":
			turns = append(turns, "Tool result: "+text)
		default:
			turns = append(turns, "User: "+text)
		}
	}
	prompt := ""
	switch {
	case len(turns) == 1 && strings.HasPrefix(turns[0], "User: "):
		prompt = strings.TrimPrefix(turns[0], "User: ")
	case len(turns) > 0:
		prompt = "The conversation so far:\n\n" + strings.Join(turns, "\n\n") + "\n\nWrite the assistant's next message, and only that."
	}
	return agyagent.Ask{Model: model(chat.Model), System: strings.Join(system, "\n\n"), Prompt: prompt}
}

// model is what agy is asked to run for a seat's id: the service prefix is
// dropped (`antigravity/gemini-helium-low`).
func model(id string) string {
	id = strings.TrimSpace(id)
	if rest, ok := strings.CutPrefix(id, ID+"/"); ok {
		return rest
	}
	if _, rest, ok := strings.Cut(id, "/"); ok {
		return rest
	}
	return id
}

func contentText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &parts)
	var b strings.Builder
	for _, part := range parts {
		if part.Type == "text" {
			b.WriteString(part.Text)
		}
	}
	return b.String()
}

func modelList(rows []catalog.Model) map[string]any {
	data := make([]any, 0, len(rows))
	for _, m := range rows {
		data = append(data, map[string]any{"id": m.ID, "name": m.Name, "supported_parameters": m.Parameters})
	}
	return map[string]any{"object": "list", "data": data}
}

func errorBody(message string) map[string]any {
	return map[string]any{"error": map[string]any{"message": message, "type": "antigravity"}}
}

func jsonResponse(request *http.Request, status int, body any) (*http.Response, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: status, Status: fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{"Content-Type": []string{"application/json"}},
		Body:   io.NopCloser(bytes.NewReader(raw)), ContentLength: int64(len(raw)), Request: request,
	}, nil
}
