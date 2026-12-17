package pwabridge

// The hub keeps its own picture of the conversation by folding every event
// into the snapshot it started from. A snapshot is then a copy under the same
// lock that numbers events, so it can never disagree with the seq it carries.
// The app folds the same events the same way; fold_test.go is the contract.

// historyRoom is how many rows a snapshot carries. A phone needs the recent
// work, not a week of it.
const historyRoom = 400

// outputRoom caps one tool row's output in a snapshot.
const outputRoom = 16 << 10

// taskRoom is how many background tasks a snapshot remembers.
const taskRoom = 50

// state is a snapshot being kept up to date.
type state struct {
	snap Snapshot
	// open is the index of the assistant or reasoning row still receiving
	// text, or -1.
	open int
}

func newState(snap Snapshot) *state {
	if snap.History == nil {
		snap.History = []Entry{}
	}
	if snap.Questions == nil {
		snap.Questions = []Question{}
	}
	if snap.Tasks == nil {
		snap.Tasks = []Task{}
	}
	st := &state{snap: snap, open: -1}
	st.trim()
	return st
}

// fold applies one event.
func (st *state) fold(ev Event) {
	s := &st.snap
	switch ev.Kind {
	case KindSaid:
		st.add(Entry{Role: "user", Text: ev.Text})
		s.Running = true
	case KindText:
		st.stream("assistant", ev.Text)
		s.Running = true
	case KindReasoning:
		if ev.Text != "" {
			st.stream("reasoning", ev.Text)
		}
		s.Running = true
	case KindToolBegin:
		st.add(Entry{Role: "tool", Tool: ev.Tool, Hint: ev.Hint, CallID: ev.CallID, Args: ev.Args, Pending: true})
		s.Running = true
	case KindToolOutput:
		if i := st.call(ev.CallID); i >= 0 {
			s.History[i].Output = clip(s.History[i].Output + ev.Text)
		}
	case KindToolEnd:
		row := Entry{Role: "tool", Tool: ev.Tool, Hint: ev.Hint, CallID: ev.CallID, Args: ev.Args,
			Output: clip(ev.Output), Failed: ev.Failed, Exit: ev.Exit}
		if i := st.call(ev.CallID); i >= 0 {
			if row.Args == "" {
				row.Args = s.History[i].Args
			}
			if row.Output == "" {
				row.Output = s.History[i].Output
			}
			s.History[i] = row
		} else {
			st.add(row)
		}
	case KindRetrying:
		st.dropAttempt()
	case KindNotice:
		st.add(Entry{Role: "notice", Text: ev.Text})
	case KindError:
		st.add(Entry{Role: "error", Text: ev.Text})
		st.settle()
	case KindTurnDone:
		st.settle()
	case KindTitle:
		s.Title = ev.Text
	case KindQuestion:
		if ev.Question != nil {
			st.ask(*ev.Question)
		}
	case KindQuestionGone:
		st.unask(ev.QuestionID)
	case KindTask:
		if ev.Task != nil {
			st.task(*ev.Task)
		}
	case KindDriver:
		if ev.Driving != nil {
			s.Driving = *ev.Driving
		}
	case KindSettings:
		// The whole set comes each time, so a field the engine can no
		// longer read goes away rather than keeping a stale value.
		if ev.Settings != nil {
			set := *ev.Settings
			s.Settings = &set
		}
	}
}

// add appends a row that is not streaming.
func (st *state) add(e Entry) {
	st.snap.History = append(st.snap.History, e)
	st.open = -1
	st.trim()
}

// stream appends text to the open row of the same role, or opens one.
func (st *state) stream(role, text string) {
	h := st.snap.History
	if st.open >= 0 && st.open < len(h) && h[st.open].Role == role {
		h[st.open].Text += text
		return
	}
	st.add(Entry{Role: role, Text: text})
	st.open = len(st.snap.History) - 1
}

// call is the index of the tool row for a call id, newest first.
func (st *state) call(id string) int {
	if id == "" {
		return -1
	}
	h := st.snap.History
	for i := len(h) - 1; i >= 0; i-- {
		if h[i].Role == "tool" && h[i].CallID == id {
			return i
		}
	}
	return -1
}

// dropAttempt removes what the failed attempt streamed: every assistant,
// reasoning and tool row since the last thing a person said. Notices and
// errors in between stay, since they say why it was tried again.
func (st *state) dropAttempt() {
	h := st.snap.History
	start := len(h)
	for start > 0 && h[start-1].Role != "user" {
		start--
	}
	kept := h[:start]
	for _, e := range h[start:] {
		switch e.Role {
		case "assistant", "reasoning", "tool":
			continue
		}
		kept = append(kept, e)
	}
	st.snap.History = kept
	st.open = -1
}

// settle ends a turn: nothing is streaming and no call is still running.
func (st *state) settle() {
	st.snap.Running = false
	st.open = -1
	for i := range st.snap.History {
		st.snap.History[i].Pending = false
	}
}

func (st *state) ask(q Question) {
	for i, have := range st.snap.Questions {
		if have.ID == q.ID {
			st.snap.Questions[i] = q
			return
		}
	}
	st.snap.Questions = append(st.snap.Questions, q)
}

func (st *state) unask(id uint64) {
	qs := st.snap.Questions[:0]
	for _, q := range st.snap.Questions {
		if q.ID != id {
			qs = append(qs, q)
		}
	}
	st.snap.Questions = qs
}

func (st *state) task(t Task) {
	for i, have := range st.snap.Tasks {
		if have.ID == t.ID {
			st.snap.Tasks[i] = t
			return
		}
	}
	st.snap.Tasks = append(st.snap.Tasks, t)
	if over := len(st.snap.Tasks) - taskRoom; over > 0 {
		st.snap.Tasks = append([]Task{}, st.snap.Tasks[over:]...)
	}
}

// trim keeps the newest historyRoom rows.
func (st *state) trim() {
	over := len(st.snap.History) - historyRoom
	if over <= 0 {
		return
	}
	st.snap.History = append([]Entry{}, st.snap.History[over:]...)
	st.snap.Truncated = true
	if st.open >= 0 {
		st.open -= over
	}
}

// copy is a snapshot nobody else holds.
func (st *state) copy(seq uint64) Snapshot {
	s := st.snap
	s.Seq = seq
	s.History = append([]Entry{}, s.History...)
	s.Questions = append([]Question{}, s.Questions...)
	s.Tasks = append([]Task{}, s.Tasks...)
	if s.Settings != nil {
		set := *s.Settings
		s.Settings = &set
	}
	return s
}

func clip(s string) string {
	if len(s) <= outputRoom {
		return s
	}
	// Keep the tail: the end of a command's output is the part that says
	// how it went.
	cut := len(s) - outputRoom
	for cut < len(s) && s[cut]&0xC0 == 0x80 {
		cut++
	}
	return s[cut:]
}
