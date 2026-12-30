// Package agyagent runs the person's own Antigravity CLI (`agy`): it finds the
// program, reads its sign-in, lists the models the account offers, asks one
// question with no tools, and runs one turn of a conversation in a folder.
//
// EVERY CALL IS ONE PROCESS. `agy -p` keeps each conversation on disk under
// its own id, and `--conversation <id>` picks it up again, so a codeaf
// conversation on Antigravity is a run of `agy -p` processes sharing one id
// rather than a session held open between turns.
//
// What the CLI prints was OBSERVED 2026-12-29 against agy 1.6.5:
//   - `agy login --status` exits 0 when signed in and prints
//     "Signed in as <email> (<method>)." Only the method is kept.
//   - `agy models` prints a progress line, then one `<id>\t<name>` per model.
//   - `-p --output-format json` prints one object: conversation_id, status,
//     response, usage{input_tokens, output_tokens, thinking_tokens,
//     cache_read_tokens}, and error when status is ERROR.
//   - `-p --output-format stream-json` prints NDJSON events: init, then
//     step_update for each step (user_input, agent_response with text_delta,
//     tool with tool_name and tool_info{parameters, output}), then result.
//   - The closing usage is the WHOLE CONVERSATION's so far, every turn of it
//     added up (a second turn of 22 output tokens after one of 39 closes on
//     61); a step_update's usage is that one model call's.
//   - `--json-schema <schema>` holds the final answer to the schema and adds
//     structured_output, the parsed answer, to the closing result.
//   - The prompt is an argument; print mode reads none from stdin.
//   - Headless runs deny any permission they would have to ask for, so a turn
//     carries its rules in --settings: `command(<prefix>)` matches a command
//     line by prefix, and `command(*)` matches every command. A glob inside a
//     prefix (`command(git push*)`) matches nothing.
package agyagent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Agent-Field/codeaf/internal/env"
)

// EnvBinary names the agy program to start in place of the first `agy` on
// PATH, for a machine whose `agy` is a wrapper a child process cannot reach.
const EnvBinary = "CODEAF_AGY_BIN"

// PromptBudget bounds the prompt one call hands agy. The prompt is an argument,
// and macOS refuses to start a program whose arguments and environment pass
// 1 MiB together.
const PromptBudget = 256 * 1024

// Binary finds agy: [EnvBinary] when it is set, else the first `agy` on PATH,
// else the place agy's own installer puts it. An app launched from the Dock
// does not inherit the login shell's PATH, so the installer's place is looked
// at too.
func Binary() (string, error) {
	if named := strings.TrimSpace(env.Get(EnvBinary)); named != "" {
		if _, err := os.Stat(named); err != nil {
			return "", fmt.Errorf("%s names %s, which is not there", EnvBinary, named)
		}
		return named, nil
	}
	if path, err := exec.LookPath("agy"); err == nil {
		return path, nil
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidate := filepath.Join(home, ".local", "bin", "agy")
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("Antigravity is not installed here: install the agy CLI, run `agy login`, or set %s to its path", EnvBinary)
}

// Status is what agy says about its sign-in, in the fields a settings row
// shows. Nothing that identifies the person is kept.
type Status struct {
	Installed bool
	Binary    string
	LoggedIn  bool
	// Method is how it is signed in, as agy names it: "Google OAuth".
	Method string
	// Version is the version agy reports, such as "1.6.5".
	Version string
}

// ReadStatus asks the installed agy whether it is signed in. A missing program
// is not an error: it answers Installed false.
func ReadStatus(ctx context.Context) Status {
	binary, err := Binary()
	if err != nil {
		return Status{}
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	status := Status{Installed: true, Binary: binary}
	if raw, err := exec.CommandContext(ctx, binary, "--version").Output(); err == nil {
		if fields := strings.Fields(string(raw)); len(fields) > 0 {
			status.Version = fields[0]
		}
	}
	out, err := exec.CommandContext(ctx, binary, "login", "--status").Output()
	status.LoggedIn = err == nil
	if status.LoggedIn {
		status.Method = signInMethod(string(out))
	}
	return status
}

// signInMethod is the method in agy's status line, the words in its last
// parentheses: "Signed in as someone@example.com (Google OAuth)." answers
// "Google OAuth". The address before it is never read into codeaf.
func signInMethod(line string) string {
	line = strings.TrimSpace(line)
	open, end := strings.LastIndex(line, "("), strings.LastIndex(line, ")")
	if open < 0 || end <= open {
		return ""
	}
	return strings.TrimSpace(line[open+1 : end])
}

// Model is one row of `agy models`.
type Model struct {
	ID   string
	Name string
}

// Models lists the models the signed-in account offers. It asks agy's service,
// so it takes a moment and fails without a network.
func Models(ctx context.Context) ([]Model, error) {
	binary, err := Binary()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "models")
	cmd.Dir = emptyDir()
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("Antigravity: %s", failure(err))
	}
	models := parseModels(string(out))
	if len(models) == 0 {
		return nil, errors.New("Antigravity listed no models: run `agy login` and try again")
	}
	return models, nil
}

// parseModels reads `agy models`: a line with a tab is a model, anything else
// (the "Fetching available models..." line) is skipped.
func parseModels(out string) []Model {
	var models []Model
	for _, line := range strings.Split(out, "\n") {
		id, name, ok := strings.Cut(strings.TrimSpace(line), "\t")
		id, name = strings.TrimSpace(id), strings.TrimSpace(name)
		if !ok || id == "" || strings.ContainsAny(id, " /") {
			continue
		}
		if name == "" {
			name = id
		}
		models = append(models, Model{ID: id, Name: name})
	}
	return models
}

// Ask is one answer with no tools: a title, a summary, a check.
type Ask struct {
	Model  string
	System string
	Prompt string
}

// Answer is what one [Ask] or one turn came back with.
type Answer struct {
	Text string
	// Structured is the answer parsed against the turn's [Turn.Schema], nil
	// when the turn had none or agy gave none.
	Structured json.RawMessage
	// Conversation is agy's id for the conversation the answer belongs to.
	Conversation string
	// InputTokens counts every token read, cached or not, and OutputTokens
	// every token written. For a turn both are the conversation's totals so
	// far, as agy reports them, not the turn's alone.
	InputTokens  int
	OutputTokens int
}

// emptyDir is where a call with no folder of its own runs, so that no rules
// file of any project is read into a title or a summary.
func emptyDir() string {
	dir := filepath.Join(os.TempDir(), "codeaf-agy-ask")
	_ = os.MkdirAll(dir, 0o700)
	return dir
}

// Once asks one question through the installed agy, in plan mode so it changes
// nothing, from a folder that holds nothing.
//
// THIS IS FOR THE SMALL JOBS AROUND A CONVERSATION, NEVER ITS TOOL LOOP. agy has
// no system prompt flag, so the system text leads the prompt.
func Once(ctx context.Context, ask Ask) (Answer, error) {
	binary, err := Binary()
	if err != nil {
		return Answer{}, err
	}
	prompt := ask.Prompt
	if system := strings.TrimSpace(ask.System); system != "" {
		prompt = system + "\n\n" + prompt
	}
	args := []string{"-p=" + Clip(prompt), "--output-format", "json", "--mode", "plan", "--disable-slash-commands"}
	if ask.Model != "" {
		args = append(args, "--model", ask.Model)
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = emptyDir()
	out, runErr := cmd.Output()
	var said result
	if err := json.Unmarshal(out, &said); err != nil {
		if runErr != nil {
			return Answer{}, fmt.Errorf("Antigravity: %s", failure(runErr))
		}
		return Answer{}, fmt.Errorf("Antigravity answered something that is not its JSON: %w", err)
	}
	return said.answer()
}

// result is agy's closing object, in both output formats.
type result struct {
	ConversationID string          `json:"conversation_id"`
	Status         string          `json:"status"`
	Response       string          `json:"response"`
	Structured     json.RawMessage `json:"structured_output"`
	Error          string          `json:"error"`
	Usage          usage           `json:"usage"`
}

type usage struct {
	InputTokens     int `json:"input_tokens"`
	OutputTokens    int `json:"output_tokens"`
	ThinkingTokens  int `json:"thinking_tokens"`
	CacheReadTokens int `json:"cache_read_tokens"`
}

// read is every token the call read, cached or not.
func (u usage) read() int { return u.InputTokens + u.CacheReadTokens }

func (r result) answer() (Answer, error) {
	if r.Status != "SUCCESS" {
		return Answer{}, fmt.Errorf("Antigravity: %s", firstLine(first(r.Error, r.Status, "the call failed")))
	}
	structured := r.Structured
	if s := strings.TrimSpace(string(structured)); s == "" || s == "null" {
		structured = nil
	}
	return Answer{
		Text: strings.TrimSpace(r.Response), Structured: structured, Conversation: r.ConversationID,
		InputTokens: r.Usage.read(), OutputTokens: r.Usage.OutputTokens + r.Usage.ThinkingTokens,
	}, nil
}

// Clip keeps a prompt within [PromptBudget]. The end holds the newest words,
// so what goes is the start of the history before them.
func Clip(prompt string) string {
	if len(prompt) <= PromptBudget {
		return prompt
	}
	const note = "(The start of this conversation was too long to pass on and is left out.)\n\n"
	tail := prompt[len(prompt)-(PromptBudget-len(note)):]
	for len(tail) > 0 && !utf8Start(tail[0]) {
		tail = tail[1:]
	}
	return note + tail
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// Turn is one turn of a conversation: agy working in Dir with its own tools.
type Turn struct {
	Dir    string
	Model  string
	Prompt string
	// Conversation is agy's id for the conversation to continue; "" starts one.
	Conversation string
	// Env is added to agy's environment, and so to every command it runs.
	Env []string
	// Allow and Deny are the turn's permission rules, in agy's spelling.
	Allow, Deny []string
	// Schema, when set, is a JSON schema the turn's final answer must meet;
	// the parsed answer comes back as [Answer.Structured].
	Schema string
}

// Step is one step_update of a turn.
type Step struct {
	Index int
	// State is ACTIVE, DONE or ERROR.
	State string
	// Type is user_input, agent_response or tool.
	Type      string
	Tool      string
	Params    map[string]any
	Output    string
	TextDelta string
	// Read is how many tokens the step's model call read, cached or not.
	Read int
}

// Event is one line of a turn's stream: Conversation is set from init on, Step
// for each step_update.
type Event struct {
	Conversation string
	Step         *Step
}

// Args is the command line for one turn.
func Args(turn Turn) []string {
	settings, _ := json.Marshal(map[string]any{"permissions": map[string]any{"allow": nonNil(turn.Allow), "deny": nonNil(turn.Deny)}})
	args := []string{
		"-p=" + Clip(turn.Prompt), "--output-format", "stream-json", "--mode", "accept-edits",
		"--disable-slash-commands", "--settings", string(settings),
	}
	if turn.Model != "" {
		args = append(args, "--model", turn.Model)
	}
	if turn.Conversation != "" {
		args = append(args, "--conversation", turn.Conversation)
	}
	if turn.Schema != "" {
		args = append(args, "--json-schema", turn.Schema)
	}
	return args
}

func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// Run runs one turn and hands each event to onEvent as it arrives, from the
// calling goroutine. A cancelled ctx interrupts agy, which saves the
// conversation as far as it got, and kills it if it has not stopped five
// seconds later.
func Run(ctx context.Context, turn Turn, onEvent func(Event)) (Answer, error) {
	binary, err := Binary()
	if err != nil {
		return Answer{}, err
	}
	cmd := exec.CommandContext(ctx, binary, Args(turn)...)
	cmd.Dir = turn.Dir
	cmd.Env = append(os.Environ(), turn.Env...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGINT) }
	cmd.WaitDelay = 5 * time.Second
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Answer{}, err
	}
	if err := cmd.Start(); err != nil {
		return Answer{}, fmt.Errorf("Antigravity would not start: %w", err)
	}
	var closing *result
	conversation := turn.Conversation
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		ev, done, ok := parseLine(scanner.Bytes())
		if !ok {
			continue
		}
		if done != nil {
			closing = done
			continue
		}
		if ev.Conversation != "" {
			conversation = ev.Conversation
		}
		ev.Conversation = conversation
		onEvent(ev)
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return Answer{Conversation: conversation}, ctx.Err()
	}
	if closing == nil {
		reason := firstLine(stderr.String())
		if reason == "" && waitErr != nil {
			reason = waitErr.Error()
		}
		return Answer{Conversation: conversation}, fmt.Errorf("Antigravity ended before it answered: %s", first(reason, "no result"))
	}
	answer, err := closing.answer()
	if answer.Conversation == "" {
		answer.Conversation = conversation
	}
	if err != nil && closing.Error == "" {
		if reason := firstLine(stderr.String()); reason != "" {
			err = fmt.Errorf("Antigravity: %s", reason)
		}
	}
	return answer, err
}

// parseLine reads one NDJSON line of a turn: an event, the closing result, or
// neither for a line that is not agy's JSON.
func parseLine(raw []byte) (Event, *result, bool) {
	var line struct {
		Event          string          `json:"event"`
		ConversationID string          `json:"conversation_id"`
		StepUpdate     json.RawMessage `json:"step_update"`
		Result         *result         `json:"result"`
	}
	if json.Unmarshal(raw, &line) != nil || line.Event == "" {
		return Event{}, nil, false
	}
	switch line.Event {
	case "init":
		return Event{Conversation: line.ConversationID}, nil, true
	case "result":
		if line.Result == nil {
			return Event{}, nil, false
		}
		return Event{}, line.Result, true
	case "step_update":
		var s struct {
			ConversationID string `json:"conversation_id"`
			StepIndex      int    `json:"step_index"`
			State          string `json:"state"`
			StepType       string `json:"step_type"`
			ToolName       string `json:"tool_name"`
			TextDelta      string `json:"text_delta"`
			Usage          usage  `json:"usage"`
			ToolInfo       struct {
				Name       string         `json:"name"`
				Parameters map[string]any `json:"parameters"`
				Output     string         `json:"output"`
			} `json:"tool_info"`
		}
		if json.Unmarshal(line.StepUpdate, &s) != nil {
			return Event{}, nil, false
		}
		step := &Step{
			Index: s.StepIndex, State: s.State, Type: s.StepType, Tool: first(s.ToolName, s.ToolInfo.Name),
			Params: s.ToolInfo.Parameters, Output: s.ToolInfo.Output, TextDelta: s.TextDelta, Read: s.Usage.read(),
		}
		return Event{Conversation: s.ConversationID, Step: step}, nil, true
	}
	return Event{}, nil, false
}

// failure is the sentence a failed run leaves: the first line agy wrote to
// stderr, or the exit itself.
func failure(err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		return firstLine(string(exit.Stderr))
	}
	return err.Error()
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(line, "error: "), "Error: "))
}

func first(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
