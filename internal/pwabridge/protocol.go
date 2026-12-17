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

	// turn.submit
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
)

// Event is one thing that happened in a conversation. Seq is per repo and
// strictly increasing; the app sends the last one it drew as last_seq.
type Event struct {
	Seq        uint64    `json:"seq"`
	Kind       string    `json:"kind"`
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
