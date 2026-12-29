package agymodel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Agent-Field/codeaf/internal/agyagent"
)

// ── A TURN WITH TOOLS IS A TURN OF AGY ITSELF ──────────────────────────────
//
// A conversation seated on Antigravity sends codeaf's turn loop through this
// transport like any model. Its request carries codeaf's tool belt, which agy
// cannot be handed, so a request WITH tools is answered by one `agy -p` in the
// conversation's folder that continues the conversation's agy conversation:
// the person's newest words go in, agy works with its own tools, and its final
// message comes back as the assistant's answer with no tool calls, which ends
// codeaf's turn.
//
// What it does on the way is streamed as reasoning, each tool as it starts and
// a line while a long one runs, so the person watches it work and codeaf's
// stall guard, which ends a stream silent for 45 seconds, sees one alive.
//
// WHAT THIS DRAFT DOES NOT DO YET (internal/claudemodel's seat does): codeaf's own
// tools (propose_task, the team tools, manual) are not served to agy; a
// correction typed into a running turn interrupts it rather than joining it;
// pictures are not passed on.

// heartbeat is how often a quiet turn says it is still working.
var heartbeat = 20 * time.Second

// seated leads the first prompt of an agy conversation codeaf starts. agy has
// no flag that adds to its system prompt.
const seated = "You are seated in codeaf as this conversation's agent. Work in this folder with your own tools. " +
	"Pushing, publishing and opening pull requests are the person's to do: say what to run instead.\n\n"

// allowRules let a headless turn run what it would otherwise have to ask for,
// which headless agy denies. Edits are allowed by the accept-edits mode.
var allowRules = []string{"command(*)"}

// outwardRules are refused even though every other command is allowed:
// pushing, opening or merging a pull request, a release, a publish. agy
// matches a rule by prefix, so each is spelled as the start of the command.
var outwardRules = []string{
	"command(git push)", "command(rtk git push)", "command(gh pr create)", "command(gh pr merge)",
	"command(gh release)", "command(npm publish)", "command(pnpm publish)", "command(cargo publish)",
}

// stepPrefix starts the id of every step agy ran that is written down, so a
// turn can tell the history agy already holds from what was said while
// another model had the conversation.
const stepPrefix = "antigravity_"

// stepOutputBudget bounds one step's recorded result, as claudemodel's does.
const stepOutputBudget = 16 * 1024

// turnLocks hold one turn at a time per conversation: two processes
// continuing one agy conversation at once would each miss the other's work.
var (
	turnLocksMu sync.Mutex
	turnLocks   = map[string]*sync.Mutex{}
)

func turnLock(dir, conversation string) *sync.Mutex {
	turnLocksMu.Lock()
	defer turnLocksMu.Unlock()
	key := dir + "\x00" + conversation
	if turnLocks[key] == nil {
		turnLocks[key] = &sync.Mutex{}
	}
	return turnLocks[key]
}

// agentTurn answers one request with tools by one turn of agy.
func (t transport) agentTurn(request *http.Request, chat chatRequest, conversation string) (*http.Response, error) {
	if t.dir == "" {
		return jsonResponse(request, http.StatusServiceUnavailable, errorBody("this conversation has no folder for Antigravity to work in"))
	}
	if t.ready != nil {
		if err := t.ready(); err != nil {
			return jsonResponse(request, http.StatusServiceUnavailable, errorBody(err.Error()))
		}
	}
	lock := turnLock(t.dir, conversation)
	lock.Lock()
	saved := readKept(t.kept)
	from := saved.Seen
	if saved.Conversation == "" {
		from = 0
	}
	prompt := turnPrompt(chat, from)
	if prompt == "" {
		lock.Unlock()
		return jsonResponse(request, http.StatusBadRequest, errorBody("there is nothing new to say to Antigravity"))
	}
	if saved.Conversation == "" {
		prompt = seated + prompt
	}
	turn := agyagent.Turn{
		Dir: t.dir, Model: model(chat.Model), Prompt: prompt, Conversation: saved.Conversation,
		Env: envFrom(request.Context()), Allow: allowRules, Deny: outwardRules,
	}
	said := len(spoken(chat.Messages))
	reader, writer := io.Pipe()
	go func() {
		defer lock.Unlock()
		t.stream(request.Context(), writer, turn, said)
	}()
	return &http.Response{
		StatusCode: http.StatusOK, Status: "200 OK", Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: reader, ContentLength: -1, Request: request,
	}, nil
}

// stream runs the turn and writes it as server-sent chunks until agy's result.
func (t transport) stream(ctx context.Context, w *io.PipeWriter, turn agyagent.Turn, said int) {
	id := fmt.Sprintf("antigravity-%d", time.Now().UnixNano())
	var mu sync.Mutex
	write := func(delta map[string]any, finish string, usage map[string]any) bool {
		mu.Lock()
		defer mu.Unlock()
		choice := map[string]any{"index": 0, "delta": delta}
		if finish != "" {
			choice["finish_reason"] = finish
		}
		chunk := map[string]any{"id": id, "object": "chat.completion.chunk", "model": turn.Model, "choices": []any{choice}}
		if usage != nil {
			chunk["usage"] = usage
		}
		line, _ := json.Marshal(chunk)
		_, err := fmt.Fprintf(w, "data: %s\n\n", line)
		return err == nil
	}
	think := func(text string) bool { return write(map[string]any{"reasoning": text}, "", nil) }

	// THE HEARTBEAT RUNS BESIDE agy, because a long command prints nothing
	// until it ends.
	var running struct {
		sync.Mutex
		what string
		at   time.Time
	}
	beatCtx, stopBeat := context.WithCancel(ctx)
	defer stopBeat()
	go func() {
		beat := time.NewTicker(heartbeat)
		defer beat.Stop()
		for {
			select {
			case <-beatCtx.Done():
				return
			case <-beat.C:
				running.Lock()
				what, at := running.what, running.at
				running.Unlock()
				if what != "" {
					think(fmt.Sprintf("still %s (%s)\n", what, time.Since(at).Round(time.Second)))
				}
			}
		}
	}()

	held := map[int]string{}
	weight := 0
	conversation := turn.Conversation
	answer, err := t.run(ctx, turn, func(ev agyagent.Event) {
		if ev.Conversation != "" && ev.Conversation != conversation {
			conversation = ev.Conversation
			// THE ID IS KEPT AS SOON AS agy NAMES IT, so a turn the person
			// stops is continued by the next one rather than started over.
			t.keep(conversation, readKept(t.kept).Seen)
		}
		step := ev.Step
		if step == nil {
			return
		}
		switch step.Type {
		case "agent_response":
			held[step.Index] += step.TextDelta
			if step.State == "DONE" && step.Read > 0 {
				weight = step.Read
			}
		case "tool":
			// TEXT BEFORE A TOOL IS agy THINKING ALOUD, so it goes up as
			// reasoning; text that ends the turn is the answer, which arrives
			// once, from the result.
			for index, text := range held {
				if index < step.Index && strings.TrimSpace(text) != "" {
					think(strings.TrimSpace(text) + "\n")
				}
				if index < step.Index {
					delete(held, index)
				}
			}
			switch step.State {
			case "ACTIVE":
				what := strings.TrimSpace(step.Tool + " " + describe(step.Params))
				running.Lock()
				running.what, running.at = what, time.Now()
				running.Unlock()
				think("▸ " + what + "\n")
			case "DONE", "ERROR":
				running.Lock()
				took := time.Since(running.at)
				running.what = ""
				running.Unlock()
				if ran, ok := stepFor(conversation, step, took); ok {
					write(map[string]any{"codeaf_steps": []ranStep{ran}}, "", nil)
				}
			}
		}
	})
	stopBeat()
	if ctx.Err() != nil {
		_ = w.CloseWithError(ctx.Err())
		return
	}
	if err != nil {
		finish(write, w, "Antigravity stopped before it answered: "+err.Error(), nil)
		return
	}
	t.keep(answer.Conversation, said+1)
	in := answer.InputTokens
	// THE RESULT'S INPUT IS EVERY CALL OF THE TURN ADDED UP, so the input
	// reported is what the turn's last call read, which is how full the
	// conversation actually is (claudemodel's stream says why that matters).
	if weight > 0 {
		in = weight
	}
	finish(write, w, answer.Text, map[string]any{"prompt_tokens": in, "completion_tokens": answer.OutputTokens, "total_tokens": in + answer.OutputTokens})
}

func finish(write func(map[string]any, string, map[string]any) bool, w *io.PipeWriter, content string, usage map[string]any) {
	if content != "" {
		write(map[string]any{"role": "assistant", "content": content}, "", nil)
	}
	write(map[string]any{}, "stop", usage)
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	_ = w.Close()
}

// describe is the part of a tool's parameters a running line names.
func describe(params map[string]any) string {
	for _, key := range []string{"CommandLine", "Path", "AbsolutePath", "Query", "Url", "Pattern"} {
		if value, ok := params[key].(string); ok && value != "" {
			if len(value) > 120 {
				value = value[:120] + "…"
			}
			return value
		}
	}
	return ""
}

// ranStep is one finished step, as the stream hands it up (internal/provider's
// StreamStepsRan); its shape is claudemodel's.
type ranStep struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
	Output    string          `json:"output"`
	IsError   bool            `json:"is_error,omitempty"`
	TookMS    int64           `json:"took_ms"`
}

// stepFor writes one of agy's finished steps down as codeaf's own call, or
// answers false for a step codeaf cannot account for faithfully.
//
// ONLY A COMMAND IS WRITTEN DOWN. agy's stream names a file tool's path and a
// summary ("2 lines, 11 bytes") but not what was written or replaced, so a
// `write` or `edit` row built from it would claim an account it does not hold.
// Those steps show while they run; what they changed is on disk, where the
// next model can read it.
func stepFor(conversation string, step *agyagent.Step, took time.Duration) (ranStep, bool) {
	if step.Tool != "run_command" {
		return ranStep{}, false
	}
	command, _ := step.Params["CommandLine"].(string)
	if command == "" {
		return ranStep{}, false
	}
	args, err := json.Marshal(map[string]any{"command": command})
	if err != nil {
		return ranStep{}, false
	}
	return ranStep{
		ID: stepPrefix + conversation + "_" + strconv.Itoa(step.Index), Name: "bash", Arguments: args,
		Output: clip(strings.ReplaceAll(step.Output, "\r\n", "\n")), IsError: step.State == "ERROR", TookMS: took.Milliseconds(),
	}, true
}

// clip keeps the head and the tail of a long output, which is where a
// command's command line and its verdict are.
func clip(output string) string {
	if len(output) <= stepOutputBudget {
		return output
	}
	head, tail := output[:stepOutputBudget*3/4], output[len(output)-stepOutputBudget/4:]
	for !utf8.ValidString(head) && len(head) > 0 {
		head = head[:len(head)-1]
	}
	for !utf8.ValidString(tail) && len(tail) > 0 {
		tail = tail[1:]
	}
	return head + "\n… (" + strconv.Itoa(len(output)-len(head)-len(tail)) + " bytes not kept) …\n" + tail
}

// keptTurn is what a conversation keeps of its agy conversation.
type keptTurn struct {
	Conversation string `json:"conversation"`
	Seen         int    `json:"seen"`
}

func readKept(path string) keptTurn {
	var k keptTurn
	if path == "" {
		return k
	}
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &k)
	}
	return k
}

// keep writes agy's conversation id and how much of the conversation it has
// been given.
func (t transport) keep(conversation string, seen int) {
	if t.kept == "" || conversation == "" {
		return
	}
	raw, _ := json.Marshal(keptTurn{Conversation: conversation, Seen: seen})
	_ = os.WriteFile(t.kept, raw, 0o600)
}

// ownHistory says a message is one of agy's own steps, which its conversation
// already holds and must not be told again.
func ownHistory(m chatMessage) bool {
	if m.Role == "tool" {
		return strings.HasPrefix(m.ToolCallID, stepPrefix)
	}
	if m.Role != "assistant" || len(m.ToolCalls) == 0 {
		return false
	}
	for _, call := range m.ToolCalls {
		if !strings.HasPrefix(call.ID, stepPrefix) {
			return false
		}
	}
	return true
}

// spoken is the conversation without agy's own steps: what was SAID, which is
// what the kept count of what agy has seen counts.
func spoken(messages []chatMessage) []chatMessage {
	out := make([]chatMessage, 0, len(messages))
	for _, m := range messages {
		if !ownHistory(m) {
			out = append(out, m)
		}
	}
	return out
}

// turnPrompt is what agy is told this turn: everything in the user role since
// the last answer (codeaf's own notes land there too, each saying it is a
// note), after whatever agy has not yet been given of the conversation from
// message from on. It follows claudemodel's turnPrompt, whose comments say why
// each rule is there.
func turnPrompt(chat chatRequest, from int) string {
	messages := spoken(chat.Messages)
	last, lastAnswer := -1, -1
	for i, m := range messages {
		switch m.Role {
		case "user":
			last = i
		case "assistant":
			lastAnswer = i
		}
	}
	if last < 0 {
		return ""
	}
	from = max(from, 0)
	begin := min(max(lastAnswer+1, from), last)
	var fresh []string
	for _, m := range messages[begin:] {
		if m.Role != "user" {
			continue
		}
		if text := strings.TrimSpace(contentText(m.Content)); text != "" {
			fresh = append(fresh, text)
		}
	}
	newest := strings.Join(fresh, "\n\n")
	var earlier []string
	for i := from; i < begin; i++ {
		m := messages[i]
		text := strings.TrimSpace(contentText(m.Content))
		if text == "" || m.Role == "system" || m.Role == "developer" {
			continue
		}
		who := "User"
		if m.Role == "assistant" {
			who = "Assistant"
		} else if m.Role == "tool" {
			who = "Tool result"
		}
		earlier = append(earlier, who+": "+text)
	}
	if len(earlier) == 0 {
		return newest
	}
	return "What was said in this conversation that you have not seen:\n\n" + strings.Join(earlier, "\n\n") + "\n\nNow:\n\n" + newest
}
