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
