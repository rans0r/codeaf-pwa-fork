// Package pwabridge serves the codeaf phone app (a PWA) over one WebSocket on
// localhost, for `tailscale serve` to put on the tailnet.
//
// The package is the fork's own code and touches nothing upstream except
// through adapter.go, which is the one file that knows internal/remote and
// internal/session. Everything else speaks the small wire in this file, so an
// upstream release that moves the engine's API breaks one file, not four.
package pwabridge

import "encoding/json"

// ProtocolVersion is the wire's version. The app shows a "please update" note
// when the bridge's is newer than the one it was built against.
const ProtocolVersion = 1

// ── client → server ─────────────────────────────────────────────────────────

// Action types the app sends.
const (
	ActionAttach   = "session.attach"
	ActionSubmit   = "turn.submit"
	ActionCancel   = "turn.cancel"
	ActionAnswer   = "question.answer"
	ActionApproval = "approval.respond"
	ActionTake     = "keyboard.take"
	ActionPing     = "ping"

	// The phone's quick-action chips. The engine reads a submitted
	// "/effort high" as words to the model, not as a command, so each chip
	// is an action of its own.
	ActionEffort     = "settings.effort"
	ActionModel      = "settings.model"
	ActionRewindList = "rewind.list"
	ActionRewindTo   = "rewind.to"
	ActionTaskStart  = "task.start"
)

// Action is one frame from the app. Only the fields its Type uses are read.
type Action struct {
	Type string `json:"type"`
	// Ref is echoed on the frame that answers this action, so the app can
	// match a refusal to the button that caused it.
	Ref string `json:"ref,omitempty"`

	// session.attach
	Repo string `json:"repo,omitempty"`
	// Epoch and LastSeq are where the app left off: the snapshot's epoch and
	// the last seq it folded. A replay is sent only within the same epoch.
	Epoch   string `json:"epoch,omitempty"`
	LastSeq uint64 `json:"last_seq,omitempty"`

	// turn.submit. The submit's Ref also rides the said event it produces.
	Text string `json:"text,omitempty"`
	// Mode is "send" (default: a new turn, or queued after the running one),
	// "steer" (into the running turn) or "queue" (always after it).
	Mode string `json:"mode,omitempty"`

	// question.answer
	QuestionID uint64 `json:"question_id,omitempty"`
	Kind       string `json:"kind,omitempty"`
	Key        string `json:"key,omitempty"`

	// approval.respond: a consent question answered by name.
	ApprovalID uint64 `json:"approval_id,omitempty"`
	Decision   string `json:"decision,omitempty"`

	// settings.effort: a rung such as "auto", "low" or "max".
	Effort string `json:"effort,omitempty"`
	// settings.model
	Model string `json:"model,omitempty"`
	// rewind.to: a RewindPoint's Index. Zero is never a point.
	Index int `json:"index,omitempty"`
	// task.start
	Brief string `json:"brief,omitempty"`
}

// Submit modes.
const (
	ModeSend  = "send"
	ModeSteer = "steer"
	ModeQueue = "queue"
)

// Approval decisions for approval.respond.
const (
	DecisionAllow       = "allow"
	DecisionDeny        = "deny"
	DecisionAlwaysAllow = "always_allow"
)

// ── server → client ─────────────────────────────────────────────────────────

// Frame types the bridge sends.
const (
	FrameHello    = "hello"
	FrameSnapshot = "state.snapshot"
	FrameEvent    = "event"
	FrameAck      = "ack"
	FrameError    = "error"
	FramePong     = "pong"
	// FrameRewindPoints answers rewind.list.
	FrameRewindPoints = "rewind.points"
)

// Frame is one message to the app.
type Frame struct {
	Type string `json:"type"`
	Ref  string `json:"ref,omitempty"`
	Repo string `json:"repo,omitempty"`

	// hello
	Version int    `json:"version,omitempty"`
	Login   string `json:"login,omitempty"`
	Repos   []Repo `json:"repos,omitempty"`

	// state.snapshot
	Snapshot *Snapshot `json:"snapshot,omitempty"`

	// event
	Event *Event `json:"event,omitempty"`

	// rewind.points: oldest first. omitzero keeps an empty list on the wire,
	// so "nothing to rewind to" reads as [] and not as a missing field.
	Points []RewindPoint `json:"points,omitzero"`

	// error
	Message string `json:"message,omitempty"`
	Code    string `json:"code,omitempty"`
}

// Error codes. The app reattaches on CodeResync and CodeStopped and shows the
// message for the rest.
const (
	CodeBadRequest  = "bad_request"
	CodeNotAttached = "not_attached"
	CodeNotOffered  = "not_offered"
	CodeFailed      = "failed"
	CodeResync      = "resync"
	CodeStopped     = "engine_stopped"
	// CodeUnsupported is an action this conversation's engine has no door
	// for, such as an effort rung on an engine with no dial.
	CodeUnsupported = "unsupported"
	// CodeBusy is an action refused while a turn is running.
	CodeBusy = "busy"
)

// Repo is one workspace the bridge will open.
type Repo struct {
	Path  string `json:"path"`
	Name  string `json:"name"`
	Open  bool   `json:"open"`
	Title string `json:"title,omitempty"`
}

// Snapshot is a whole conversation, for a first attach or a reattach whose
// last_seq fell out of the ring.
type Snapshot struct {
	// Epoch names the life of the bridge's view of this repo. Seqs count
	// from 1 in each epoch.
	Epoch     string     `json:"epoch,omitempty"`
	Seq       uint64     `json:"seq"`
	Title     string     `json:"title,omitempty"`
	History   []Entry    `json:"history"`
	Questions []Question `json:"questions"`
	Tasks     []Task     `json:"tasks"`
	Running   bool       `json:"running"`
	Driving   bool       `json:"driving"`
	// Settings is absent when the engine could not say.
	Settings *Settings `json:"settings,omitempty"`
	// Truncated says older history was left out to keep the frame small.
	Truncated bool `json:"truncated,omitempty"`
}

// Entry is one row of history.
type Entry struct {
	// Role is "user", "assistant", "reasoning", "tool", "notice" or "error".
	Role   string `json:"role"`
	Text   string `json:"text,omitempty"`
	Tool   string `json:"tool,omitempty"`
	Hint   string `json:"hint,omitempty"`
	CallID string `json:"call_id,omitempty"`
	Args   string `json:"args,omitempty"`
	Output string `json:"output,omitempty"`
	Failed bool   `json:"failed,omitempty"`
	Exit   *int   `json:"exit,omitempty"`
	// Pending is a tool call that has begun and not ended.
	Pending bool `json:"pending,omitempty"`
}

// Event kinds.
const (
	KindSaid         = "said"        // a person's message opened a turn (Text)
	KindText         = "text"        // assistant text delta (Text)
	KindReasoning    = "reasoning"   // reasoning delta (Text), or empty while thinking
	KindToolBegin    = "tool_begin"  // CallID, Tool, Hint, Args
	KindToolOutput   = "tool_output" // CallID, Text: live stdout/stderr
	KindToolEnd      = "tool_end"    // CallID, Tool, Hint, Output, Failed, Exit
	KindRetrying     = "retrying"    // Text: drop what this attempt streamed
	KindNotice       = "notice"      // Text
	KindError        = "error"       // Text: the turn ended abnormally
	KindTurnDone     = "turn_done"
	KindTitle        = "title"           // Text
	KindQuestion     = "question"        // Question: opened or changed
	KindQuestionGone = "question_closed" // QuestionID, Text: why
	KindTask         = "task"            // Task
	KindDriver       = "driver"          // Driving
	KindSettings     = "settings"        // Settings: replaces the snapshot's
)

// kindReset never reaches the wire. An engine sends it after a rewind, with
// the history as it now stands, and the hub starts a new epoch on it.
const kindReset = "reset"

// Event is one thing that happened in a conversation. Seq is per repo and
// strictly increasing; the app sends the last one it drew as last_seq.
type Event struct {
	Seq  uint64 `json:"seq"`
	Kind string `json:"kind"`
	// Ref is on a said event: the ref of the turn.submit that produced it,
	// for the app to clear that message from its outbox. Every phone on the
	// repo sees it, so refs should be unique to the phone that makes them.
	Ref        string    `json:"ref,omitempty"`
	Turn       uint64    `json:"turn,omitempty"`
	Text       string    `json:"text,omitempty"`
	Tool       string    `json:"tool,omitempty"`
	Hint       string    `json:"hint,omitempty"`
	CallID     string    `json:"call_id,omitempty"`
	Args       string    `json:"args,omitempty"`
	Output     string    `json:"output,omitempty"`
	Failed     bool      `json:"failed,omitempty"`
	Exit       *int      `json:"exit,omitempty"`
	From       string    `json:"from,omitempty"`
	Question   *Question `json:"question,omitempty"`
	QuestionID uint64    `json:"question_id,omitempty"`
	Task       *Task     `json:"task,omitempty"`
	Driving    *bool     `json:"driving,omitempty"`
	Settings   *Settings `json:"settings,omitempty"`

	// history is a kindReset's conversation.
	history []Entry
}

// Settings is what the quick-action chips show. Model and Effort are left
// out when the engine cannot say.
type Settings struct {
	Model string `json:"model,omitempty"`
	// Effort is the rung the next turn will use, "auto" when the model
	// decides. It may differ from the rung asked for: a level set on the
	// model itself outranks the conversation's.
	Effort          string `json:"effort,omitempty"`
	EffortSupported bool   `json:"effort_supported"`
}

// RewindPoint is one message the conversation can be cut back to. Rewinding
// to it drops that message and everything after it.
type RewindPoint struct {
	Index int `json:"index"`
	// Label is the message's first line, clipped for a list row.
	Label string `json:"label"`
	// Said is the whole message, for the app to put back in the composer as
	// the terminal does. It is left out when it is too long for a list.
	Said string `json:"said,omitempty"`
}

// Question is anything the engine is waiting on a person for: an approval, a
// task proposal, a connect offer. The app draws Options as buttons and sends
// the chosen Key back with question.answer.
type Question struct {
	ID      uint64   `json:"id"`
	Kind    string   `json:"kind"`
	Head    string   `json:"head"`
	Reason  string   `json:"reason,omitempty"`
	Detail  string   `json:"detail,omitempty"`
	Options []Option `json:"options"`
}

// Option is one answer to a Question.
type Option struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// Task is a background worker's state.
type Task struct {
	ID     uint64 `json:"id"`
	Title  string `json:"title,omitempty"`
	State  string `json:"state,omitempty"`
	Branch string `json:"branch,omitempty"`
	Result string `json:"result,omitempty"`
}

func decodeAction(raw []byte) (Action, error) {
	var a Action
	err := json.Unmarshal(raw, &a)
	return a, err
}
