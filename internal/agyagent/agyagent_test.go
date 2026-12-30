package agyagent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMain lets this test binary stand in for agy: started with FAKE_AGY set,
// it answers the commands codeaf runs the way agy 1.6.5 was observed to, so
// the driver is held without a network or a sign-in.
func TestMain(m *testing.M) {
	if os.Getenv("FAKE_AGY") != "" {
		os.Exit(fakeAgy(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func fakeAgy(args []string) int {
	if path := os.Getenv("FAKE_AGY_ARGS"); path != "" {
		raw, _ := json.Marshal(args)
		_ = os.WriteFile(path, raw, 0o600)
	}
	joined := strings.Join(args, " ")
	switch {
	case joined == "--version":
		fmt.Println("1.6.5")
		return 0
	case joined == "login --status":
		if os.Getenv("FAKE_AGY_SIGNED_OUT") != "" {
			fmt.Println("Not signed in.")
			return 1
		}
		fmt.Println("Signed in as someone@example.com (Google OAuth).")
		return 0
	case joined == "models":
		fmt.Print("Fetching available models...\ngemini-helium-high\tGemini Helium (High)\ngemini-helium-low\tGemini Helium (Low)\n")
		return 0
	}
	prompt, format := "", ""
	for i, a := range args {
		if strings.HasPrefix(a, "-p=") {
			prompt = strings.TrimPrefix(a, "-p=")
		}
		if a == "--output-format" && i+1 < len(args) {
			format = args[i+1]
		}
	}
	out := json.NewEncoder(os.Stdout)
	if strings.Contains(prompt, "headless-denied") {
		fmt.Fprintln(os.Stderr, `agy: no output produced — a tool required the "command" permission that headless mode cannot prompt for, so it was auto-denied.`)
		return 1
	}
	closing := map[string]any{"conversation_id": "conv-1", "status": "SUCCESS", "response": "pong\n",
		"usage": map[string]any{"input_tokens": 100, "output_tokens": 5, "thinking_tokens": 3, "cache_read_tokens": 900}}
	if strings.Contains(prompt, "fail") {
		closing = map[string]any{"conversation_id": "conv-1", "status": "ERROR", "response": "", "error": "Error: quota exhausted"}
	}
	for i, a := range args {
		if a == "--json-schema" && i+1 < len(args) {
			closing["structured_output"] = map[string]any{"done": true}
		}
	}
	if format == "json" {
		_ = out.Encode(closing)
		return 0
	}
	step := func(fields map[string]any) {
		fields["conversation_id"] = "conv-1"
		_ = out.Encode(map[string]any{"event": "step_update", "step_update": fields})
	}
	_ = out.Encode(map[string]any{"event": "init", "conversation_id": "conv-1", "init": map[string]any{"model": "gemini-helium-low"}})
	step(map[string]any{"step_index": 0, "state": "DONE", "step_type": "user_input"})
	step(map[string]any{"step_index": 1, "state": "DONE", "step_type": "agent_response", "usage": map[string]any{"input_tokens": 40, "cache_read_tokens": 60}})
	params := map[string]any{"CommandLine": "echo hi"}
	step(map[string]any{"step_index": 2, "state": "ACTIVE", "step_type": "tool", "tool_name": "run_command", "tool_info": map[string]any{"name": "run_command", "parameters": params}})
	step(map[string]any{"step_index": 2, "state": "DONE", "step_type": "tool", "tool_name": "run_command", "tool_info": map[string]any{"name": "run_command", "parameters": params, "output": "Command exited with code 0.\n\nCommand output:\nhi\r\n"}})
	step(map[string]any{"step_index": 3, "state": "ACTIVE", "step_type": "agent_response", "text_delta": "pong"})
	_ = out.Encode(map[string]any{"event": "result", "result": closing})
	return 0
}

// fake points Binary at this test binary acting as agy, and answers the file
// its arguments are written to.
func fake(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvBinary, self)
	t.Setenv("FAKE_AGY", "1")
	args := filepath.Join(t.TempDir(), "args.json")
	t.Setenv("FAKE_AGY_ARGS", args)
	return args
}

func readArgs(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var args []string
	if err := json.Unmarshal(raw, &args); err != nil {
		t.Fatal(err)
	}
	return args
}

func TestBinaryNamedByEnvMustExist(t *testing.T) {
	t.Setenv(EnvBinary, filepath.Join(t.TempDir(), "missing-agy"))
	if _, err := Binary(); err == nil || !strings.Contains(err.Error(), EnvBinary) {
		t.Fatalf("Binary() error = %v, want one naming %s", err, EnvBinary)
	}
}

func TestReadStatusKeepsTheMethodAndNotTheAddress(t *testing.T) {
	fake(t)
	status := ReadStatus(context.Background())
	if !status.Installed || !status.LoggedIn || status.Method != "Google OAuth" || status.Version != "1.6.5" {
		t.Fatalf("ReadStatus() = %+v", status)
	}
	if strings.Contains(fmt.Sprintf("%+v", status), "@") {
		t.Fatalf("status kept the sign-in address: %+v", status)
	}
}

func TestReadStatusSignedOut(t *testing.T) {
	fake(t)
	t.Setenv("FAKE_AGY_SIGNED_OUT", "1")
	status := ReadStatus(context.Background())
	if !status.Installed || status.LoggedIn || status.Method != "" {
		t.Fatalf("ReadStatus() = %+v, want installed and signed out", status)
	}
}

func TestModelsSkipsTheProgressLine(t *testing.T) {
	fake(t)
	models, err := Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []Model{{"gemini-helium-high", "Gemini Helium (High)"}, {"gemini-helium-low", "Gemini Helium (Low)"}}
	if fmt.Sprint(models) != fmt.Sprint(want) {
		t.Fatalf("Models() = %v, want %v", models, want)
	}
}

func TestOnceLeadsWithTheSystemTextInPlanMode(t *testing.T) {
	argsFile := fake(t)
	answer, err := Once(context.Background(), Ask{Model: "gemini-helium-low", System: "Be brief.", Prompt: "ping"})
	if err != nil {
		t.Fatal(err)
	}
	if answer.Text != "pong" || answer.InputTokens != 1000 || answer.OutputTokens != 8 || answer.Conversation != "conv-1" {
		t.Fatalf("Once() = %+v", answer)
	}
	args := strings.Join(readArgs(t, argsFile), " ")
	for _, want := range []string{"-p=Be brief.\n\nping", "--mode plan", "--model gemini-helium-low", "--output-format json"} {
		if !strings.Contains(args, want) {
			t.Fatalf("args %q lack %q", args, want)
		}
	}
}

func TestOnceSaysAgysError(t *testing.T) {
	fake(t)
	_, err := Once(context.Background(), Ask{Prompt: "fail please"})
	if err == nil || err.Error() != "Antigravity: quota exhausted" {
		t.Fatalf("Once() error = %v", err)
	}
}

func TestRunStreamsStepsAndAnswers(t *testing.T) {
	argsFile := fake(t)
	var steps []Step
	conversation := ""
	answer, err := Run(context.Background(), Turn{
		Dir: t.TempDir(), Model: "gemini-helium-low", Prompt: "say pong", Conversation: "conv-0",
		Allow: []string{"command(*)"}, Deny: []string{"command(git push)"},
	}, func(ev Event) {
		conversation = ev.Conversation
		if ev.Step != nil {
			steps = append(steps, *ev.Step)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if answer.Text != "pong" || answer.Conversation != "conv-1" || conversation != "conv-1" {
		t.Fatalf("Run() = %+v, conversation %q", answer, conversation)
	}
	if len(steps) != 5 || steps[3].Tool != "run_command" || steps[3].State != "DONE" || steps[3].Params["CommandLine"] != "echo hi" || steps[1].Read != 100 {
		t.Fatalf("steps = %+v", steps)
	}
	args := readArgs(t, argsFile)
	joined := strings.Join(args, " ")
	for _, want := range []string{"--mode accept-edits", "--conversation conv-0", "--output-format stream-json"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args %q lack %q", joined, want)
		}
	}
	var settings struct {
		Permissions struct{ Allow, Deny []string } `json:"permissions"`
	}
	for i, a := range args {
		if a == "--settings" {
			_ = json.Unmarshal([]byte(args[i+1]), &settings)
		}
	}
	if fmt.Sprint(settings.Permissions.Deny) != "[command(git push)]" || fmt.Sprint(settings.Permissions.Allow) != "[command(*)]" {
		t.Fatalf("settings = %+v", settings)
	}
}

func TestRunSaysWhyAgyGaveNoResult(t *testing.T) {
	fake(t)
	_, err := Run(context.Background(), Turn{Dir: t.TempDir(), Prompt: "headless-denied"}, func(Event) {})
	if err == nil || !strings.Contains(err.Error(), "auto-denied") {
		t.Fatalf("Run() error = %v, want agy's stderr line", err)
	}
}

func TestClipKeepsTheNewestWords(t *testing.T) {
	long := strings.Repeat("é", PromptBudget) + "NEWEST"
	clipped := Clip(long)
	if len(clipped) > PromptBudget || !strings.HasSuffix(clipped, "NEWEST") || !strings.HasPrefix(clipped, "(The start") {
		t.Fatalf("Clip() kept %d bytes, suffix ok %v", len(clipped), strings.HasSuffix(clipped, "NEWEST"))
	}
	if short := "hello"; Clip(short) != short {
		t.Fatal("Clip() changed a short prompt")
	}
}

// agy enforces a schema on a turn's final answer and hands the parsed answer
// back beside the text (observed 2026-12-30, agy 1.6.5: result.structured_output).
func TestRunAsksForTheSchemaAndAnswersItsStructuredResult(t *testing.T) {
	argsFile := fake(t)
	schema := `{"type":"object","properties":{"done":{"type":"boolean"}},"required":["done"]}`
	answer, err := Run(context.Background(), Turn{Dir: t.TempDir(), Prompt: "report", Schema: schema}, func(Event) {})
	if err != nil {
		t.Fatal(err)
	}
	if string(answer.Structured) != `{"done":true}` {
		t.Fatalf("Structured = %q", answer.Structured)
	}
	args := readArgs(t, argsFile)
	found := false
	for i, a := range args {
		if a == "--json-schema" && i+1 < len(args) && args[i+1] == schema {
			found = true
		}
	}
	if !found {
		t.Fatalf("args %q lack the schema", args)
	}
}
