package pwabridge

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Agent-Field/codeaf/internal/config"
	"github.com/Agent-Field/codeaf/internal/effort"
	"github.com/Agent-Field/codeaf/internal/guard"
	"github.com/Agent-Field/codeaf/internal/remote"
	"github.com/Agent-Field/codeaf/internal/session"
)

// This file is the one place the bridge knows codeaf's own client. It turns a
// *remote.Client into an Engine: a conversation the hub can number, fold and
// fan out, and the four things a phone can do to it.

// remoteEngine is an Engine over a remote client.
type remoteEngine struct {
	client *remote.Client
	agent  *remote.Agent
	out    chan Event

	start Snapshot

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	stops  []func()

	mu      sync.Mutex
	turn    uint64
	running bool
	closed  bool
	// live is the newest turn that has started, and waiting counts
	// follow-ups queued behind it that have not.
	live    uint64
	waiting int
	// sending makes two phones pressing send at once take turns, so both
	// cannot find the conversation idle and start a turn each.
	sending sync.Mutex
	// pumped is every turn stream already being forwarded, so a turn that
	// reaches the bridge by two roads is drawn once.
	pumped map[<-chan session.Event]bool

	// shown is the settings the phones were last told, so a change is
	// announced once whether the bridge made it or the engine pushed it.
	settingsMu sync.Mutex
	shown      Settings
}

// eventRoom is how many events may wait for the hub's pump.
const eventRoom = 512

// OpenRemote wraps a client that has already been dialled. It reads the
// conversation as it stands, then starts listening for everything after.
func OpenRemote(client *remote.Client) (Engine, error) {
	ctx, cancel := context.WithCancel(context.Background())
	e := &remoteEngine{
		client: client,
		agent:  client.Agent(),
		out:    make(chan Event, eventRoom),
		ctx:    ctx,
		cancel: cancel,
		pumped: map[<-chan session.Event]bool{},
	}

	// The lanes are opened BEFORE the transcript is read, so nothing that
	// happens between the two is lost. A question or task that arrives twice
	// folds into the same row. The settings' wake is taken before they are
	// read for the same reason.
	settingsMoved := e.agent.WriterChanges()
	questions, stopQ := e.agent.WatchQuestions()
	tasks, stopT := e.agent.WatchTaskUpdates()
	titles, stopTitle := e.agent.WatchTitle()
	e.stops = append(e.stops, stopQ, stopT, stopTitle)

	entries, live, stopLive := e.agent.AttachReplay()
	e.stops = append(e.stops, stopLive)

	e.start = Snapshot{
		Title:     e.agent.Title(),
		History:   historyOf(entries),
		Questions: questionsOf(e.agent.OpenQuestions()),
		Tasks:     []Task{},
		Running:   live != nil,
		Driving:   client.Driver().Yours,
	}
	e.shown = e.settings()
	shown := e.shown
	e.start.Settings = &shown
	e.running = live != nil

	if live != nil {
		e.turn++
		e.live = e.turn
		e.pumpTurn(turnPlan{turn: e.turn}, live)
	}
	e.pumpLane("pwabridge.questions", questions)
	e.pumpLane("pwabridge.tasks", tasks)
	e.pumpLane("pwabridge.title", titles)
	e.spawn("pwabridge.follow", e.follow)
	e.spawn("pwabridge.driver", e.watchDriver)
	e.spawn("pwabridge.settings", func() { e.watchSettings(settingsMoved) })
	e.spawn("pwabridge.health", e.watchHealth)
	guard.Go("pwabridge.closer", func() {
		<-e.ctx.Done()
		e.wg.Wait()
		close(e.out)
	})
	return e, nil
}

func (e *remoteEngine) State(context.Context) (Snapshot, error) { return e.start, nil }

func (e *remoteEngine) Events() <-chan Event { return e.out }

// spawn runs fn on a guarded goroutine the closer waits for. Nothing new
// starts once the engine is closing, so the closer's wait can end.
func (e *remoteEngine) spawn(scope string, fn func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return
	}
	e.wg.Add(1)
	guard.Go(scope, func() {
		defer e.wg.Done()
		fn()
	})
}

// emit hands one event to the hub, unless the engine is closing.
func (e *remoteEngine) emit(ev Event) bool {
	select {
	case e.out <- ev:
		return true
	case <-e.ctx.Done():
		return false
	}
}

// turnPlan says how one turn stream is forwarded.
type turnPlan struct {
	turn uint64
	// said, when not empty, is emitted when the turn's first event arrives,
	// so a queued message appears where its turn starts and not in the
	// middle of the one before it.
	said string
	// ref is the submit's, carried on said.
	ref string
	// queued is a follow-up waiting behind the running turn: the
	// conversation counts as busy until it starts or is turned away.
	queued bool
	// steered is a steer's tail. It repeats the running turn, which is
	// forwarded already, until the words fall through into a turn of their
	// own; only that turn is forwarded, under a new number.
	steered bool
}

// pumpTurn forwards one turn's events.
func (e *remoteEngine) pumpTurn(plan turnPlan, events <-chan session.Event) {
	if !e.claim(events) {
		return
	}
	if plan.queued {
		e.mu.Lock()
		e.waiting++
		e.mu.Unlock()
	}
	e.spawn("pwabridge.turn", func() {
		defer e.release(events)
		e.forward(plan, events)
	})
}

func (e *remoteEngine) forward(plan turnPlan, events <-chan session.Event) {
	turn, pending, started, queued := plan.turn, plan.said, false, plan.queued
	said := func() bool { return e.emit(Event{Kind: KindSaid, Turn: turn, Text: pending, Ref: plan.ref}) }
	gated := plan.steered
	var steerID uint64
	spent := false
	finish := func() {
		if !started {
			if queued {
				e.mu.Lock()
				e.waiting--
				e.mu.Unlock()
			}
			return
		}
		e.ended(turn)
	}
	for {
		var ev session.Event
		var ok bool
		select {
		case <-e.ctx.Done():
			return
		case ev, ok = <-events:
		}
		if !ok {
			// A follow-up the engine turned away still shows what was
			// sent.
			if pending != "" && !gated {
				said()
			}
			finish()
			return
		}
		if gated {
			// A steer's tail is read to its end, or the engine's pump
			// would wait on it, but only this steer's own news counts:
			// the first acceptance on it is its own, and every steer's
			// news reaches every tail.
			if spent || ev.Steer == nil {
				continue
			}
			if steerID == 0 {
				if ev.Kind == session.EventSteerAccepted {
					steerID = ev.Steer.ID
				}
				continue
			}
			if ev.Steer.ID != steerID {
				continue
			}
			switch ev.Kind {
			case session.EventSteerConsumed:
				spent = true
			case session.EventSteerFellThrough:
				// The words now wait for a turn of their own, on
				// this same channel.
				gated, queued = false, true
				turn = e.nextTurn()
				e.mu.Lock()
				e.waiting++
				e.mu.Unlock()
			}
			continue
		}
		if e.agent != nil && e.agent.ReplayCovers(ev) {
			// The transcript read at open already holds this.
			continue
		}
		if !started {
			started = true
			e.started(turn, queued)
		}
		if pending != "" {
			if !said() {
				return
			}
			pending = ""
		}
		out, keep := turnEvent(ev)
		if !keep {
			continue
		}
		out.Turn = turn
		if out.Kind == KindTurnDone || out.Kind == KindError {
			e.ended(turn)
		}
		if !e.emit(out) {
			return
		}
	}
}

// started marks turn as the one running now. The engine runs one turn at a
// time, so whichever started last is the live one, whatever its number.
func (e *remoteEngine) started(turn uint64, queued bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if queued {
		e.waiting--
	}
	e.live = turn
	e.running = true
}

// ended marks a turn over. Only the live turn's end makes the conversation
// idle: an older one ending says nothing about the one after.
func (e *remoteEngine) ended(turn uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if turn == e.live {
		e.running = false
	}
}

// release forgets a stream whose pump has finished.
func (e *remoteEngine) release(events <-chan session.Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.pumped, events)
}

// claim marks a turn stream as forwarded, and says whether it was not yet.
func (e *remoteEngine) claim(events <-chan session.Event) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if events == nil || e.pumped[events] {
		return false
	}
	e.pumped[events] = true
	return true
}

// pumpLane forwards a standing lane: questions, tasks or the title.
func (e *remoteEngine) pumpLane(scope string, events <-chan session.Event) {
	if events == nil {
		return
	}
	e.spawn(scope, func() {
		for {
			select {
			case <-e.ctx.Done():
				return
			case ev, ok := <-events:
				if !ok {
					return
				}
				if out, keep := laneEvent(ev); keep && !e.emit(out) {
					return
				}
			}
		}
	})
}

// follow forwards turns that another window started, a terminal on the
// workstation included.
func (e *remoteEngine) follow() {
	turns := e.client.Follow()
	for {
		select {
		case <-e.ctx.Done():
			return
		case t, ok := <-turns:
			if !ok {
				return
			}
			if t.Replay {
				// The link dropped and came back. A turn that was
				// running may have ended unseen, so this view is closed
				// and the next attach opens a fresh one.
				e.emit(Event{Kind: KindNotice, Text: "reconnected to the engine; reloading"})
				guard.Go("pwabridge.close", func() { _ = e.Close() })
				return
			}
			// A turn the transcript read at open already covers, or one
			// already being forwarded, is not drawn again.
			if t.Events == nil || (t.Covered != nil && t.Covered()) {
				continue
			}
			// Another window's turn is announced when it is queued, so it
			// counts as waiting until its first event.
			e.pumpTurn(turnPlan{turn: e.nextTurn(), said: strings.TrimSpace(t.Said), queued: true}, t.Events)
		}
	}
}

// watchDriver forwards who holds the keyboard.
func (e *remoteEngine) watchDriver() {
	last := e.client.Driver().Yours
	for {
		wake := e.client.DriverChanged()
		select {
		case <-e.ctx.Done():
			return
		case <-wake:
		}
		now := e.client.Driver().Yours
		if now == last {
			continue
		}
		last = now
		driving := now
		if !e.emit(Event{Kind: KindDriver, Driving: &driving}) {
			return
		}
	}
}

// healthEvery is how often the bridge asks whether the link has given up.
// The client redials by itself for minutes before it does.
const healthEvery = 5 * time.Second

// watchHealth closes the engine once its client has stopped for good, so the
// hub tells every phone and the registry opens a fresh one on the next attach.
func (e *remoteEngine) watchHealth() {
	tick := time.NewTicker(healthEvery)
	defer tick.Stop()
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-tick.C:
		}
		if err := e.client.Err(); err != nil {
			e.emit(Event{Kind: KindError, Text: err.Error()})
			guard.Go("pwabridge.close", func() { _ = e.Close() })
			return
		}
	}
}

func (e *remoteEngine) nextTurn() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.turn++
	return e.turn
}

// isRunning says whether a message now would land in or behind a turn.
func (e *remoteEngine) isRunning() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running || e.waiting > 0
}

// Submit sends a person's message. Pressing send on the phone is asking for
// the keyboard, so the bridge takes it first when a terminal holds it.
func (e *remoteEngine) Submit(ctx context.Context, text, mode, ref string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("there is nothing to send")
	}
	e.sending.Lock()
	defer e.sending.Unlock()
	if err := e.drive(); err != nil {
		return err
	}
	switch mode {
	case ModeSteer:
		if !e.isRunning() {
			return e.submitTurn(ctx, text, ref)
		}
		tail, err := e.agent.Steer(text)
		// Over the wire the refusal arrives as its words, not the sentinel.
		if errors.Is(err, session.ErrNothingToSteer) || (err != nil && err.Error() == session.ErrNothingToSteer.Error()) {
			// The turn ended, or the one queued has not started yet:
			// the words go as a message of their own.
			return e.followUp(text, ref)
		}
		if err != nil {
			return err
		}
		if err := e.emitSaid(text, ref); err != nil {
			return err
		}
		// The tail is a second view of the running turn, which is
		// forwarded already; only a turn the words fall through into is
		// new.
		e.pumpTurn(turnPlan{steered: true}, tail)
		return nil
	case ModeQueue:
		if !e.isRunning() {
			return e.submitTurn(ctx, text, ref)
		}
		return e.followUp(text, ref)
	case "", ModeSend:
		if e.isRunning() {
			return e.followUp(text, ref)
		}
		return e.submitTurn(ctx, text, ref)
	default:
		return errors.New("unknown send mode " + mode)
	}
}

// drive takes the keyboard when a terminal holds it. Anything a person
// presses on the phone is asking for it, as a send is.
func (e *remoteEngine) drive() error {
	if e.client.Driver().Yours {
		return nil
	}
	return e.client.Take()
}

func (e *remoteEngine) followUp(text, ref string) error {
	events, err := e.agent.FollowUp(text)
	if err != nil {
		return err
	}
	e.pumpTurn(turnPlan{turn: e.nextTurn(), said: text, ref: ref, queued: true}, events)
	return nil
}

func (e *remoteEngine) submitTurn(ctx context.Context, text, ref string) error {
	events, err := e.agent.Submit(ctx, text)
	if err != nil {
		return err
	}
	turn := e.nextTurn()
	e.started(turn, false)
	if !e.emit(Event{Kind: KindSaid, Turn: turn, Text: text, Ref: ref}) {
		return ErrClosed
	}
	e.pumpTurn(turnPlan{turn: turn}, events)
	return nil
}

// currentTurn is the turn running now, which a steer's words belong to.
func (e *remoteEngine) currentTurn() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.live
}

func (e *remoteEngine) emitSaid(text, ref string) error {
	turn := e.currentTurn()
	if !e.emit(Event{Kind: KindSaid, Turn: turn, Text: text, Ref: ref}) {
		return ErrClosed
	}
	return nil
}

// Answer resolves a question with one of its keys.
func (e *remoteEngine) Answer(_ context.Context, id uint64, kind, key string) error {
	if id == 0 || key == "" {
		return errors.New("an answer needs a question and a key")
	}
	return e.agent.ResolveQuestion(session.Answer{
		At:   time.Now(),
		Kind: session.QuestionKind(kind),
		ID:   id,
		Key:  key,
		From: "phone",
	})
}

// Interrupt stops the running turn. Like the terminal's escape key it does
// not wait.
func (e *remoteEngine) Interrupt(context.Context) error {
	e.agent.Interrupt()
	return nil
}

// Take asks for the keyboard.
func (e *remoteEngine) Take(context.Context) error { return e.client.Take() }

// ── settings, rewind and tasks ──────────────────────────────────────────────

// settings reads the model and the thinking rung. Both are memory reads of
// the fact set the engine pushes, so this asks the wire nothing.
func (e *remoteEngine) settings() Settings {
	s := Settings{Model: e.agent.Model(), EffortSupported: e.agent.EffortSupported()}
	if s.EffortSupported {
		s.Effort = e.agent.ResolvedEffort()
		if s.Effort == "" {
			// No rung is the model deciding, which the terminal calls auto.
			s.Effort = config.EffortWord(effort.None)
		}
	}
	return s
}

// noteSettings tells the phones the settings when they differ from what they
// were last told. It is called after the bridge's own change and on every
// push, and whichever reads the change first announces it.
func (e *remoteEngine) noteSettings() bool {
	e.settingsMu.Lock()
	defer e.settingsMu.Unlock()
	now := e.settings()
	if now == e.shown {
		return true
	}
	e.shown = now
	return e.emit(Event{Kind: KindSettings, Settings: &now})
}

// watchSettings announces a change another window made, or the engine's
// correction of one this bridge assumed.
func (e *remoteEngine) watchSettings(moved <-chan struct{}) {
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-moved:
		}
		// The next wake is registered before this one is read, so a push
		// between the two is not missed.
		moved = e.agent.WriterChanges()
		if !e.noteSettings() {
			return
		}
	}
}

// SetEffort sets the conversation's thinking rung, by any of the words the
// terminal's /effort takes.
func (e *remoteEngine) SetEffort(_ context.Context, word string) error {
	if !e.agent.EffortSupported() {
		return refuse(CodeUnsupported, "this conversation's engine has no effort setting")
	}
	rung, ok := effort.Parse(word)
	if !ok {
		return refuse(CodeBadRequest, word+" is not an effort; say one of "+strings.Join(config.EffortChoices, ", "))
	}
	e.sending.Lock()
	defer e.sending.Unlock()
	if err := e.drive(); err != nil {
		return err
	}
	took, err := e.agent.SetConversationEffortChecked(rung.String())
	if err != nil {
		return err
	}
	if !took {
		return errors.New("the engine did not take effort " + config.EffortWord(rung))
	}
	e.noteSettings()
	return nil
}

// SetModel switches the conversation's model. The checked setter reports
// only an ownership refusal and assumes the rest took; the engine's next push
// of its facts lands over the assumption, and the phones are told what it
// says.
func (e *remoteEngine) SetModel(_ context.Context, model string) error {
	// The terminal reads "auto" as un-pinning the model, which the checked
	// setter does not do; refusing it is better than naming a model "auto".
	if strings.EqualFold(strings.TrimSpace(model), "auto") {
		return refuse(CodeBadRequest, "pick a model by name; auto is set at the terminal")
	}
	e.sending.Lock()
	defer e.sending.Unlock()
	if err := e.drive(); err != nil {
		return err
	}
	if err := e.agent.SetModelChecked(model); err != nil {
		return err
	}
	e.noteSettings()
	return nil
}

// rewindRoom is how many points a list carries: the newest ones, which are
// what a phone rewinds to.
const rewindRoom = 50

// rewindLabelRoom and rewindSaidRoom bound a point's label (runes) and the
// words put back in the composer (bytes).
const (
	rewindLabelRoom = 80
	rewindSaidRoom  = 8 << 10
)

// RewindPoints is the messages a person said that the conversation can be
// cut back to. The cuts inside a turn the terminal also offers are left out:
// on a phone a list of messages is the list to pick from.
func (e *remoteEngine) RewindPoints(context.Context) ([]RewindPoint, error) {
	return rewindPointsOf(e.agent.RewindPoints()), nil
}

func rewindPointsOf(points []session.RewindPoint) []RewindPoint {
	out := []RewindPoint{}
	for _, p := range points {
		if !p.Turn {
			continue
		}
		rp := RewindPoint{Index: p.Index, Label: label(p.Said, rewindLabelRoom)}
		if len(p.Said) <= rewindSaidRoom {
			rp.Said = p.Said
		}
		out = append(out, rp)
	}
	if over := len(out) - rewindRoom; over > 0 {
		out = out[over:]
	}
	return out
}

// label is the first non-blank line of s, cut to room runes.
func label(s string, room int) string {
	line := ""
	for l := range strings.SplitSeq(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			line = l
			break
		}
	}
	if utf8.RuneCountInString(line) <= room {
		return line
	}
	runes := []rune(line)
	return strings.TrimSpace(string(runes[:room-1])) + "…"
}

// Rewind cuts the conversation back to a point. The engine refuses while a
// turn runs; the bridge refuses first, by name, when it can see one.
func (e *remoteEngine) Rewind(_ context.Context, index int) error {
	e.sending.Lock()
	defer e.sending.Unlock()
	if e.isRunning() {
		return refuse(CodeBusy, "a turn is running; stop it or let it finish before rewinding")
	}
	if err := e.drive(); err != nil {
		return err
	}
	if _, err := e.agent.RewindAt(index); err != nil {
		// Over the wire the refusal arrives as its words, not the sentinel.
		switch msg := err.Error(); {
		case msg == session.ErrTurnInFlight.Error():
			return refuse(CodeBusy, msg)
		case msg == session.ErrNothingToRewind.Error(),
			strings.Contains(msg, "is not a rewind point"):
			// A list read before someone else rewound points at a cut
			// that is gone: the phone should read the list again.
			return refuse(CodeBadRequest, msg)
		}
		return err
	}
	// RewindAt answers with what it dropped; what is left is read again,
	// as the terminal rebuilds its own view after a rewind.
	if !e.emit(Event{Kind: kindReset, history: historyOf(e.agent.Transcript())}) {
		return ErrClosed
	}
	return nil
}

// taskStartLate is the terminal's words for a start the engine never
// confirmed. Trying again could start the work twice, so it says so.
const taskStartLate = "the engine has not confirmed the start; the task may already be running"

// StartTask hands a brief to a background task the way the terminal's
// `/task <brief>` does: a leading "solo", or the profile's standing choice of
// one worker, starts it on one. The terminal's --best, --cheap and --on stay
// part of the brief here.
func (e *remoteEngine) StartTask(ctx context.Context, brief string) error {
	brief = strings.TrimSpace(brief)
	solo := config.TaskStartAt(config.ProfileDir()) == config.TaskStartSingle
	if word, rest, _ := strings.Cut(brief, " "); word == "solo" {
		brief, solo = strings.TrimSpace(rest), true
	}
	if brief == "" {
		return refuse(CodeBadRequest, "say what the task is")
	}
	e.sending.Lock()
	defer e.sending.Unlock()
	if err := e.drive(); err != nil {
		return err
	}
	_, _, note, err := e.agent.StartTask(ctx, brief, solo)
	if errors.Is(err, session.ErrSendUnanswered) {
		return errors.New(taskStartLate)
	}
	if err != nil {
		return err
	}
	// The task's own row arrives on the task lane. A note is the engine's
	// word on where the work stands, which only an unusual start has.
	if note != "" {
		e.emit(Event{Kind: KindNotice, Text: note})
	}
	return nil
}

// Close leaves the conversation. The engine on the workstation keeps running;
// only this window goes away.
func (e *remoteEngine) Close() error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	e.mu.Unlock()
	e.cancel()
	for _, stop := range e.stops {
		stop()
	}
	return e.client.Close()
}

// ── translation ─────────────────────────────────────────────────────────────

// turnEvent is one event of a turn on the wire. Questions, tasks and the
// title ride their own lanes, so the copies a turn also carries are dropped.
func turnEvent(ev session.Event) (Event, bool) {
	switch ev.Kind {
	case session.EventTextDelta:
		return Event{Kind: KindText, Text: ev.Text}, ev.Text != ""
	case session.EventReasoning:
		return Event{Kind: KindReasoning, Text: ev.Text}, ev.Text != ""
	case session.EventToolBegin:
		return Event{Kind: KindToolBegin, Tool: ev.Tool, Hint: ev.Hint, CallID: ev.CallID, Args: argsOf(ev)}, true
	case session.EventToolOutput:
		return Event{Kind: KindToolOutput, CallID: ev.CallID, Text: clip(ev.Text)}, ev.Text != ""
	case session.EventToolEnd:
		return Event{Kind: KindToolEnd, Tool: ev.Tool, Hint: ev.Hint, CallID: ev.CallID, Args: argsOf(ev), Output: clip(ev.Output), Exit: ev.Exit}, true
	case session.EventToolFailed:
		return Event{Kind: KindToolEnd, Tool: ev.Tool, Hint: ev.Hint, CallID: ev.CallID, Args: argsOf(ev), Output: clip(ev.Output), Exit: ev.Exit, Failed: true}, true
	case session.EventRetrying:
		return Event{Kind: KindRetrying, Text: ev.Text}, true
	case session.EventNotice, session.EventRowNews:
		return Event{Kind: KindNotice, Text: ev.Text}, ev.Text != ""
	case session.EventCompacting:
		return Event{Kind: KindNotice, Text: "compacting the conversation"}, true
	case session.EventCompacted:
		return Event{Kind: KindNotice, Text: "conversation compacted"}, true
	case session.EventError:
		return Event{Kind: KindError, Text: errorWords(ev)}, true
	case session.EventTurnDone:
		return Event{Kind: KindTurnDone}, true
	}
	return Event{}, false
}

// laneEvent is one event of a standing lane on the wire.
func laneEvent(ev session.Event) (Event, bool) {
	switch ev.Kind {
	case session.EventQuestion:
		if ev.Question == nil {
			return Event{}, false
		}
		if !ev.Question.Open() {
			return Event{Kind: KindQuestionGone, QuestionID: ev.Question.ID, Text: ev.Question.Withdrawn.Reason}, true
		}
		q := questionOf(*ev.Question)
		return Event{Kind: KindQuestion, Question: &q}, true
	case session.EventQuestionWithdrawn:
		if ev.Question == nil {
			return Event{}, false
		}
		reason := ""
		if ev.Question.Withdrawn != nil {
			reason = ev.Question.Withdrawn.Reason
		}
		return Event{Kind: KindQuestionGone, QuestionID: ev.Question.ID, Text: reason}, true
	case session.EventQuestionAnswered:
		if ev.Answer == nil {
			return Event{}, false
		}
		return Event{Kind: KindQuestionGone, QuestionID: ev.Answer.ID, Text: "answered"}, true
	case session.EventTaskProposal, session.EventTaskUpdate:
		if ev.Task == nil {
			return Event{}, false
		}
		t := Task{ID: ev.Task.ID, Title: ev.Task.Title, State: string(ev.Task.State), Branch: ev.Task.Branch, Result: ev.Task.Result}
		return Event{Kind: KindTask, Task: &t}, true
	case session.EventTitleChanged:
		return Event{Kind: KindTitle, Text: ev.Text}, ev.Text != ""
	}
	return Event{}, false
}

func argsOf(ev session.Event) string {
	if ev.ArgsText != "" {
		return ev.ArgsText
	}
	return ev.Args
}

func errorWords(ev session.Event) string {
	if ev.ErrWords != "" {
		return ev.ErrWords
	}
	if ev.Err != nil {
		return ev.Err.Error()
	}
	if ev.Text != "" {
		return ev.Text
	}
	return "the turn stopped"
}

func questionOf(q session.Question) Question {
	opts := q.Options
	if len(opts) == 0 {
		opts = session.AnswerOptions(q.Kind)
	}
	out := Question{ID: q.ID, Kind: string(q.Kind), Head: q.Head, Reason: q.Reason, Options: make([]Option, 0, len(opts))}
	for _, o := range opts {
		out.Options = append(out.Options, Option{Key: o.Key, Label: o.Label})
	}
	return out
}

func questionsOf(qs []session.Question) []Question {
	out := make([]Question, 0, len(qs))
	for _, q := range qs {
		if q.Open() {
			out = append(out, questionOf(q))
		}
	}
	return out
}

// historyOf is the transcript as the app draws it. Lines the session wrote to
// its model, and not to a person, are left out.
func historyOf(entries []session.DisplayEntry) []Entry {
	out := make([]Entry, 0, len(entries))
	for _, d := range entries {
		if d.ForModel {
			continue
		}
		switch d.Role {
		case "user":
			out = append(out, Entry{Role: "user", Text: d.Text})
		case "assistant":
			if strings.TrimSpace(d.Text) != "" {
				out = append(out, Entry{Role: "assistant", Text: d.Text})
			}
		case "tool":
			out = append(out, Entry{Role: "tool", Tool: d.Tool, Hint: d.Hint, CallID: d.CallID, Args: d.Args, Output: clip(d.Output)})
		case "note", "aside":
			if strings.TrimSpace(d.Text) != "" {
				out = append(out, Entry{Role: "notice", Text: d.Text})
			}
		}
	}
	return out
}
