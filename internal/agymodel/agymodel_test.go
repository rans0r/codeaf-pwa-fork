package agymodel

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Agent-Field/codeaf/internal/agyagent"
	"github.com/Agent-Field/codeaf/internal/catalog"
)

func post(t *testing.T, client *http.Client, body map[string]any) *http.Response {
	t.Helper()
	raw, _ := json.Marshal(body)
	request, _ := http.NewRequest(http.MethodPost, Address+"/chat/completions", strings.NewReader(string(raw)))
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

// chunks reads a streamed answer into its deltas and its last usage.
func chunks(t *testing.T, response *http.Response) ([]map[string]any, map[string]any) {
	t.Helper()
	defer response.Body.Close()
	var deltas []map[string]any
	var usage map[string]any
	scanner := bufio.NewScanner(response.Body)
	for scanner.Scan() {
		line, ok := strings.CutPrefix(scanner.Text(), "data: ")
		if !ok || line == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta map[string]any `json:"delta"`
			} `json:"choices"`
			Usage map[string]any `json:"usage"`
		}
		if err := json.Unmarshal([]byte(line), &chunk); err != nil {
			t.Fatalf("chunk %q: %v", line, err)
		}
		if len(chunk.Choices) > 0 {
			deltas = append(deltas, chunk.Choices[0].Delta)
		}
		if chunk.Usage != nil {
			usage = chunk.Usage
		}
	}
	return deltas, usage
}

var belt = []any{map[string]any{"type": "function", "function": map[string]any{"name": "bash", "parameters": map[string]any{}}}}

func TestModelsAnswerTheAccountsListing(t *testing.T) {
	client := &http.Client{Transport: transport{list: func(context.Context) ([]catalog.Model, error) {
		return []catalog.Model{{ID: "gemini-helium-low", Name: "Gemini Helium (Low)"}}, nil
	}}}
	response, err := client.Get(Address + "/models")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var list struct {
		Data []struct{ ID string } `json:"data"`
	}
	_ = json.NewDecoder(response.Body).Decode(&list)
	if len(list.Data) != 1 || list.Data[0].ID != "gemini-helium-low" {
		t.Fatalf("models = %+v", list)
	}
}

func TestACallWithoutToolsIsOneAsk(t *testing.T) {
	var asked agyagent.Ask
	client := &http.Client{Transport: transport{ask: func(_ context.Context, ask agyagent.Ask) (agyagent.Answer, error) {
		asked = ask
		return agyagent.Answer{Text: "A title", InputTokens: 10, OutputTokens: 2}, nil
	}}}
	response := post(t, client, map[string]any{"model": "antigravity/gemini-helium-low", "messages": []any{
		map[string]any{"role": "system", "content": "Name this conversation."},
		map[string]any{"role": "user", "content": "fix the login bug"},
	}})
	defer response.Body.Close()
	var answer struct {
		Choices []struct {
			Message struct{ Content string } `json:"message"`
		} `json:"choices"`
	}
	_ = json.NewDecoder(response.Body).Decode(&answer)
	if asked.Model != "gemini-helium-low" || asked.System != "Name this conversation." || asked.Prompt != "fix the login bug" {
		t.Fatalf("asked %+v", asked)
	}
	if len(answer.Choices) != 1 || answer.Choices[0].Message.Content != "A title" {
		t.Fatalf("answer = %+v", answer)
	}
}

func TestASignedOutAgyReadsAsAServiceThatIsDown(t *testing.T) {
	client := &http.Client{Transport: transport{ask: func(context.Context, agyagent.Ask) (agyagent.Answer, error) {
		return agyagent.Answer{}, errors.New("Antigravity: not signed in")
	}}}
	response := post(t, client, map[string]any{"messages": []any{map[string]any{"role": "user", "content": "hi"}}})
	response.Body.Close()
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", response.StatusCode)
	}
}

func TestAMissingAgyRefusesATurnBeforeItsStream(t *testing.T) {
	client := ClientAt(Seat{Dir: t.TempDir()})
	client.Transport = transport{ready: func() error { return errors.New("Antigravity is not installed here") }, dir: t.TempDir()}
	response := post(t, client, map[string]any{"tools": belt, "messages": []any{map[string]any{"role": "user", "content": "hi"}}})
	response.Body.Close()
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", response.StatusCode)
	}
}

// scripted is a run that plays one observed turn: words, one command, the answer.
func scripted(turns *[]agyagent.Turn) func(context.Context, agyagent.Turn, func(agyagent.Event)) (agyagent.Answer, error) {
	return func(_ context.Context, turn agyagent.Turn, on func(agyagent.Event)) (agyagent.Answer, error) {
		*turns = append(*turns, turn)
		on(agyagent.Event{Conversation: "conv-1"})
		on(agyagent.Event{Conversation: "conv-1", Step: &agyagent.Step{Index: 1, State: "DONE", Type: "agent_response", TextDelta: "Let me look.", Read: 5000}})
		params := map[string]any{"CommandLine": "go test ./..."}
		on(agyagent.Event{Conversation: "conv-1", Step: &agyagent.Step{Index: 2, State: "ACTIVE", Type: "tool", Tool: "run_command", Params: params}})
		on(agyagent.Event{Conversation: "conv-1", Step: &agyagent.Step{Index: 2, State: "DONE", Type: "tool", Tool: "run_command", Params: params, Output: "ok\r\n"}})
		on(agyagent.Event{Conversation: "conv-1", Step: &agyagent.Step{Index: 3, State: "DONE", Type: "tool", Tool: "edit_file", Params: map[string]any{"Path": "/x/main.go"}}})
		on(agyagent.Event{Conversation: "conv-1", Step: &agyagent.Step{Index: 4, State: "DONE", Type: "agent_response", TextDelta: "Tests pass.", Read: 7000}})
		return agyagent.Answer{Text: "Tests pass.", Conversation: "conv-1", InputTokens: 12000, OutputTokens: 40}, nil
	}
}

func TestATurnStreamsItsWorkAndRecordsItsCommands(t *testing.T) {
	var turns []agyagent.Turn
	kept := filepath.Join(t.TempDir(), "antigravity-session.json")
	client := &http.Client{Transport: transport{run: scripted(&turns), dir: t.TempDir(), kept: kept}}
	response := post(t, client, map[string]any{"model": "antigravity/gemini-helium-low", "tools": belt, "messages": []any{
		map[string]any{"role": "system", "content": "codeaf's own prompt"},
		map[string]any{"role": "user", "content": "run the tests"},
	}})
	deltas, usage := chunks(t, response)

	var reasoning, content string
	var steps []ranStep
	for _, d := range deltas {
		if r, ok := d["reasoning"].(string); ok {
			reasoning += r
		}
		if c, ok := d["content"].(string); ok {
			content += c
		}
		if raw, ok := d["codeaf_steps"]; ok {
			encoded, _ := json.Marshal(raw)
			var batch []ranStep
			_ = json.Unmarshal(encoded, &batch)
			steps = append(steps, batch...)
		}
	}
	if !strings.Contains(reasoning, "Let me look.") || !strings.Contains(reasoning, "▸ run_command go test ./...") || strings.Contains(reasoning, "Tests pass.") {
		t.Fatalf("reasoning = %q", reasoning)
	}
	if content != "Tests pass." {
		t.Fatalf("content = %q", content)
	}
	if len(steps) != 1 || steps[0].Name != "bash" || string(steps[0].Arguments) != `{"command":"go test ./..."}` || steps[0].Output != "ok\n" || !strings.HasPrefix(steps[0].ID, stepPrefix) {
		t.Fatalf("steps = %+v, want only the command, as bash", steps)
	}
	if usage["prompt_tokens"] != float64(7000) {
		t.Fatalf("usage = %v, want the last call's read as the prompt", usage)
	}
	if len(turns) != 1 || turns[0].Model != "gemini-helium-low" || turns[0].Conversation != "" || !strings.HasPrefix(turns[0].Prompt, seated) || !strings.HasSuffix(turns[0].Prompt, "run the tests") {
		t.Fatalf("turn = %+v", turns)
	}
	if strings.Join(turns[0].Deny, " ") == "" || !strings.Contains(strings.Join(turns[0].Deny, " "), "command(git push)") {
		t.Fatalf("deny rules = %v", turns[0].Deny)
	}
	if got := readKept(kept); got.Conversation != "conv-1" || got.Seen != 3 {
		t.Fatalf("kept = %+v, want conv-1 having seen 3", got)
	}
}

func TestTheNextTurnContinuesWithOnlyTheNewWords(t *testing.T) {
	var turns []agyagent.Turn
	kept := filepath.Join(t.TempDir(), "antigravity-session.json")
	client := &http.Client{Transport: transport{run: scripted(&turns), dir: t.TempDir(), kept: kept}}
	first := []any{
		map[string]any{"role": "system", "content": "codeaf's own prompt"},
		map[string]any{"role": "user", "content": "run the tests"},
	}
	chunks(t, post(t, client, map[string]any{"tools": belt, "messages": first}))
	// The history as codeaf keeps it: agy's recorded command, then its answer.
	second := append(first,
		map[string]any{"role": "assistant", "content": "", "tool_calls": []any{map[string]any{"id": stepPrefix + "conv-1_2"}}},
		map[string]any{"role": "tool", "tool_call_id": stepPrefix + "conv-1_2", "content": "ok"},
		map[string]any{"role": "assistant", "content": "Tests pass."},
		map[string]any{"role": "user", "content": "now commit"},
	)
	chunks(t, post(t, client, map[string]any{"tools": belt, "messages": second}))
	if len(turns) != 2 || turns[1].Conversation != "conv-1" || turns[1].Prompt != "now commit" {
		t.Fatalf("second turn = %+v", turns[len(turns)-1])
	}
}

func TestATurnAfterAnotherModelHearsWhatItMissed(t *testing.T) {
	chat := chatRequest{Messages: []chatMessage{
		{Role: "system", Content: json.RawMessage(`"prompt"`)},
		{Role: "user", Content: json.RawMessage(`"first"`)},
		{Role: "assistant", Content: json.RawMessage(`"from agy"`)},
		{Role: "user", Content: json.RawMessage(`"asked another model"`)},
		{Role: "assistant", Content: json.RawMessage(`"another model said"`)},
		{Role: "user", Content: json.RawMessage(`"back to agy"`)},
	}}
	got := turnPrompt(chat, 3)
	if !strings.Contains(got, "User: asked another model") || !strings.Contains(got, "Assistant: another model said") || !strings.HasSuffix(got, "Now:\n\nback to agy") || strings.Contains(got, "first") {
		t.Fatalf("turnPrompt = %q", got)
	}
}

func TestPreferredFallsBackToTheFirstListedModel(t *testing.T) {
	if got := PreferredIn([]catalog.Model{{ID: "gemini-x"}, {ID: Preferred}}); got != Preferred {
		t.Fatalf("PreferredIn = %q", got)
	}
	if got := PreferredIn([]catalog.Model{{ID: "gemini-x"}}); got != "gemini-x" {
		t.Fatalf("PreferredIn = %q", got)
	}
}

var reportSchema = map[string]any{"type": "object", "properties": map[string]any{"done": map[string]any{"type": "boolean"}}, "required": []any{"done"}}

var reportBelt = []any{
	map[string]any{"type": "function", "function": map[string]any{"name": "bash", "parameters": map[string]any{}}},
	map[string]any{"type": "function", "function": map[string]any{"name": "stage_result", "description": "Report this stage.", "parameters": reportSchema}},
}

// A FACTORY STAGE ENDS ONLY ON ITS REPORT TOOL, and codeaf's last word to a
// stage that answered in prose is a request that requires that tool. agy cannot
// be handed codeaf's tools, but it can be held to a schema, so the required
// call is answered as agy's structured answer.
func TestARequiredToolIsAnsweredAsAgysStructuredAnswer(t *testing.T) {
	var turns []agyagent.Turn
	run := func(_ context.Context, turn agyagent.Turn, on func(agyagent.Event)) (agyagent.Answer, error) {
		turns = append(turns, turn)
		on(agyagent.Event{Conversation: "conv-1"})
		return agyagent.Answer{Text: `{"done":true}`, Structured: json.RawMessage(`{"done":true}`), Conversation: "conv-1", OutputTokens: 9}, nil
	}
	client := &http.Client{Transport: transport{run: run, dir: t.TempDir(), kept: filepath.Join(t.TempDir(), "kept.json")}}
	response := post(t, client, map[string]any{
		"model": "antigravity/gemini-helium-low", "tools": reportBelt,
		"tool_choice": map[string]any{"type": "function", "function": map[string]any{"name": "stage_result"}},
		"messages": []any{
			map[string]any{"role": "user", "content": "scan the repository"},
			map[string]any{"role": "assistant", "content": "Here are the findings."},
			map[string]any{"role": "user", "content": "End by calling stage_result with your final result."},
		},
	})
	deltas, _ := chunks(t, response)
	var calls []any
	content := ""
	for _, d := range deltas {
		if c, ok := d["tool_calls"].([]any); ok {
			calls = append(calls, c...)
		}
		if c, ok := d["content"].(string); ok {
			content += c
		}
	}
	if len(calls) != 1 {
		t.Fatalf("tool calls = %v (content %q), want the one required call", calls, content)
	}
	call := calls[0].(map[string]any)
	function := call["function"].(map[string]any)
	id, _ := call["id"].(string)
	if function["name"] != "stage_result" || function["arguments"] != `{"done":true}` || id == "" || strings.HasPrefix(id, stepPrefix) {
		t.Fatalf("call = %v, want stage_result with agy's answer under an id that is not one of agy's own steps", call)
	}
	if content != "" {
		t.Fatalf("content = %q, want the call alone", content)
	}
	want, _ := json.Marshal(reportSchema)
	if len(turns) != 1 || turns[0].Schema != string(want) {
		t.Fatalf("turn schema = %q, want the tool's parameters %s", turns[0].Schema, want)
	}
	if !strings.Contains(turns[0].Prompt, "End by calling stage_result") || !strings.Contains(turns[0].Prompt, "stage_result") || !strings.Contains(turns[0].Prompt, "Report this stage.") {
		t.Fatalf("prompt = %q, want the request and what the call is", turns[0].Prompt)
	}
}

// What codeaf answers a call agy made through a schema is news to agy: a
// refused report says why, and agy has to hear it to try again.
func TestTheAnswerToAgysCallIsToldToAgy(t *testing.T) {
	chat := chatRequest{Messages: []chatMessage{
		{Role: "user", Content: json.RawMessage(`"scan"`)},
		{Role: "assistant", ToolCalls: []toolCall{{ID: callPrefix + "1"}}},
		{Role: "tool", ToolCallID: callPrefix + "1", Content: json.RawMessage(`"not reported: files is required"`)},
	}}
	got := turnPrompt(chat, 1)
	if !strings.Contains(got, "not reported: files is required") || strings.Contains(got, "scan") {
		t.Fatalf("turnPrompt = %q, want codeaf's answer to the call alone", got)
	}
}

// agy's closing usage counts the WHOLE CONVERSATION (observed 2026-12-30: a
// second turn reported output 61 after turns of 39 and 22). codeaf reads a
// turn's usage as that turn's, and adds its output to the next request's size,
// so a conversation's running total read as one turn's makes a long
// conversation look full long before it is.
func TestATurnsUsageIsThatTurnsAlone(t *testing.T) {
	totals := []int{40, 100}
	call := 0
	run := func(_ context.Context, turn agyagent.Turn, on func(agyagent.Event)) (agyagent.Answer, error) {
		on(agyagent.Event{Conversation: "conv-1"})
		on(agyagent.Event{Conversation: "conv-1", Step: &agyagent.Step{Index: call, State: "DONE", Type: "agent_response", Read: 7000}})
		out := totals[call]
		call++
		return agyagent.Answer{Text: "ok", Conversation: "conv-1", InputTokens: 7000 * call, OutputTokens: out}, nil
	}
	client := &http.Client{Transport: transport{run: run, dir: t.TempDir(), kept: filepath.Join(t.TempDir(), "kept.json")}}
	first := []any{map[string]any{"role": "user", "content": "one"}}
	_, usage := chunks(t, post(t, client, map[string]any{"tools": belt, "messages": first}))
	if usage["completion_tokens"] != float64(40) {
		t.Fatalf("first usage = %v", usage)
	}
	second := append(first, map[string]any{"role": "assistant", "content": "ok"}, map[string]any{"role": "user", "content": "two"})
	_, usage = chunks(t, post(t, client, map[string]any{"tools": belt, "messages": second}))
	if usage["completion_tokens"] != float64(60) || usage["prompt_tokens"] != float64(7000) {
		t.Fatalf("second usage = %v, want this turn's 60 written and the last call's 7000 read", usage)
	}
}
