package pwabridge

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/Agent-Field/codeaf/internal/guard"
)

// One phone's WebSocket. A connection is attached to at most one workspace at
// a time; attaching to another lets go of the first.

const (
	// readLimit bounds one frame from the app. A prompt is text.
	readLimit = 1 << 20
	// writeTimeout is how long one frame may take to leave.
	writeTimeout = 10 * time.Second
	// pingEvery keeps the link and any proxy on it from going idle, and
	// notices a phone that has gone without saying so.
	pingEvery = 25 * time.Second
	// outRoom is how many frames may queue for the writer.
	outRoom = 256
	// actionTimeout bounds one action against the engine.
	actionTimeout = 30 * time.Second
	// actionRoom is how many actions may wait for the one before them.
	actionRoom = 32
)

type conn struct {
	ws    *websocket.Conn
	reg   *Registry
	log   *slog.Logger
	login string

	ctx    context.Context
	cancel context.CancelFunc
	out    chan Frame
	acts   chan Action

	mu  sync.Mutex
	hub *Hub
	sub *Subscription

	// feed orders the frames of the attached workspace. It is held while
	// one is queued, and gen counts attachments, so a feed that was let go
	// can never queue a frame after the next attachment's first.
	feed sync.Mutex
	gen  uint64
}

func serveConn(ctx context.Context, ws *websocket.Conn, reg *Registry, log *slog.Logger, login string) {
	ctx, cancel := context.WithCancel(ctx)
	c := &conn{ws: ws, reg: reg, log: log, login: login, ctx: ctx, cancel: cancel, out: make(chan Frame, outRoom), acts: make(chan Action, actionRoom)}
	ws.SetReadLimit(readLimit)
	defer c.close()

	var wg sync.WaitGroup
	wg.Add(2)
	guard.Go("pwabridge.writer", func() { defer wg.Done(); c.write() })
	guard.Go("pwabridge.keepalive", func() { defer wg.Done(); c.keepalive() })
	// The worker is not waited for: an action already on its way to the
	// engine finishes even after the phone has gone.
	guard.Go("pwabridge.actions", c.work)

	c.send(Frame{Type: FrameHello, Version: ProtocolVersion, Login: login, Repos: reg.List()})
	c.read()
	cancel()
	wg.Wait()
}

func (c *conn) close() {
	c.cancel()
	c.detach()
	_ = c.ws.Close(websocket.StatusNormalClosure, "")
}

// send queues a frame. A phone that has stopped reading for longer than a
// write may take is cut off rather than letting frames pile up without end.
func (c *conn) send(f Frame) bool {
	select {
	case c.out <- f:
		return true
	case <-c.ctx.Done():
		return false
	default:
	}
	wait := time.NewTimer(2 * writeTimeout)
	defer wait.Stop()
	select {
	case c.out <- f:
		return true
	case <-c.ctx.Done():
		return false
	case <-wait.C:
		c.log.Warn("phone stopped reading, closing its connection")
		c.cancel()
		return false
	}
}

func (c *conn) write() {
	for {
		select {
		case <-c.ctx.Done():
			return
		case f := <-c.out:
			raw, err := json.Marshal(f)
			if err != nil {
				c.log.Error("encoding a frame", "err", err)
				continue
			}
			wctx, done := context.WithTimeout(c.ctx, writeTimeout)
			err = c.ws.Write(wctx, websocket.MessageText, raw)
			done()
			if err != nil {
				c.cancel()
				return
			}
		}
	}
}

func (c *conn) keepalive() {
	tick := time.NewTicker(pingEvery)
	defer tick.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-tick.C:
			pctx, done := context.WithTimeout(c.ctx, writeTimeout)
			err := c.ws.Ping(pctx)
			done()
			if err != nil {
				c.cancel()
				return
			}
		}
	}
}

func (c *conn) read() {
	for {
		kind, raw, err := c.ws.Read(c.ctx)
		if err != nil {
			return
		}
		if kind != websocket.MessageText {
			c.send(Frame{Type: FrameError, Code: CodeBadRequest, Message: "frames are JSON text"})
			continue
		}
		a, err := decodeAction(raw)
		if err != nil {
			c.send(Frame{Type: FrameError, Code: CodeBadRequest, Message: "that frame is not valid JSON"})
			continue
		}
		c.handle(a)
	}
}

// handle answers what can be answered at once and queues the rest. Actions
// run one at a time and in the order they came, off the read loop, so a
// submit that waits on the engine never stops a cancel from arriving.
func (c *conn) handle(a Action) {
	switch a.Type {
	case ActionPing:
		c.send(Frame{Type: FramePong, Ref: a.Ref})
		return
	case ActionCancel:
		// Stopping a turn jumps the queue: it is most wanted when the
		// action before it is stuck.
		hub := c.attached()
		if hub == nil {
			c.send(Frame{Type: FrameError, Ref: a.Ref, Code: CodeNotAttached, Message: "open a project first"})
			return
		}
		guard.Go("pwabridge.cancel", func() { c.run(hub, a) })
		return
	}
	select {
	case c.acts <- a:
	default:
		c.send(Frame{Type: FrameError, Ref: a.Ref, Code: CodeFailed, Message: "too many actions are waiting; try again"})
	}
}

// work runs queued actions in order until the phone goes.
func (c *conn) work() {
	for {
		select {
		case <-c.ctx.Done():
			return
		case a := <-c.acts:
			if a.Type == ActionAttach {
				c.attach(a)
				continue
			}
			hub := c.attached()
			if hub == nil {
				c.send(Frame{Type: FrameError, Ref: a.Ref, Code: CodeNotAttached, Message: "open a project first"})
				continue
			}
			c.run(hub, a)
		}
	}
}

// run carries one action to the engine and answers it. The engine is not
// asked under the connection's context: a phone that locks right after
// pressing send must not cancel the turn it just started.
func (c *conn) run(hub *Hub, a Action) {
	ctx, done := context.WithTimeout(context.Background(), actionTimeout)
	defer done()
	err := c.act(ctx, hub.Engine(), a)
	if err != nil {
		c.log.Info("action refused", "type", a.Type, "repo", hub.Repo(), "err", err)
		code := CodeFailed
		if errors.Is(err, errBadAction) {
			code = CodeBadRequest
		}
		c.send(Frame{Type: FrameError, Ref: a.Ref, Repo: hub.Repo(), Code: code, Message: err.Error()})
		return
	}
	c.send(Frame{Type: FrameAck, Ref: a.Ref, Repo: hub.Repo()})
}

var errBadAction = errors.New("unknown action")

func (c *conn) act(ctx context.Context, eng Engine, a Action) error {
	switch a.Type {
	case ActionSubmit:
		c.log.Info("message sent", "login", c.login, "mode", a.Mode, "chars", len(a.Text))
		return eng.Submit(ctx, a.Text, a.Mode)
	case ActionCancel:
		return eng.Interrupt(ctx)
	case ActionTake:
		return eng.Take(ctx)
	case ActionAnswer:
		c.log.Info("question answered", "login", c.login, "kind", a.Kind, "key", a.Key)
		return eng.Answer(ctx, a.QuestionID, a.Kind, a.Key)
	case ActionApproval:
		key, ok := approvalKeys[a.Decision]
		if !ok {
			return errors.Join(errBadAction, errors.New("decision must be allow, deny or always_allow"))
		}
		c.log.Info("approval answered", "login", c.login, "decision", a.Decision)
		return eng.Answer(ctx, a.ApprovalID, "consent", key)
	}
	return errors.Join(errBadAction, errors.New("unknown action "+a.Type))
}

// approvalKeys are the consent question's own answer keys.
var approvalKeys = map[string]string{
	DecisionAllow:       "1",
	DecisionAlwaysAllow: "2",
	DecisionDeny:        "3",
}

func (c *conn) attached() *Hub {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hub
}

func (c *conn) detach() {
	c.feed.Lock()
	c.gen++
	c.mu.Lock()
	sub := c.sub
	c.hub, c.sub = nil, nil
	c.mu.Unlock()
	c.feed.Unlock()
	if sub != nil {
		sub.Close()
	}
}

func (c *conn) attach(a Action) {
	ctx, done := context.WithTimeout(c.ctx, actionTimeout)
	defer done()
	hub, err := c.reg.Get(ctx, a.Repo)
	if err != nil {
		code := CodeFailed
		if errors.Is(err, ErrNotOffered) {
			code = CodeNotOffered
		}
		c.log.Info("attach refused", "repo", a.Repo, "err", err)
		c.send(Frame{Type: FrameError, Ref: a.Ref, Repo: a.Repo, Code: code, Message: err.Error()})
		return
	}
	att, err := hub.Attach(a.Epoch, a.LastSeq)
	if err != nil {
		c.detach()
		c.send(Frame{Type: FrameError, Ref: a.Ref, Repo: hub.Repo(), Code: CodeStopped, Message: err.Error()})
		return
	}

	// The swap and the first frames happen under feed, so nothing from the
	// feed being let go can land after them.
	c.feed.Lock()
	c.gen++
	gen := c.gen
	c.mu.Lock()
	old := c.sub
	c.hub, c.sub = hub, att.Sub
	c.mu.Unlock()
	if att.Snapshot != nil {
		c.send(Frame{Type: FrameSnapshot, Ref: a.Ref, Repo: hub.Repo(), Snapshot: att.Snapshot})
	} else {
		c.send(Frame{Type: FrameAck, Ref: a.Ref, Repo: hub.Repo()})
		for i := range att.Replay {
			c.send(Frame{Type: FrameEvent, Repo: hub.Repo(), Event: &att.Replay[i]})
		}
	}
	c.feed.Unlock()
	if old != nil {
		old.Close()
	}
	c.log.Info("phone attached", "login", c.login, "repo", hub.Repo(), "last_seq", a.LastSeq, "snapshot", att.Snapshot != nil, "replayed", len(att.Replay))
	guard.Go("pwabridge.forward", func() { c.forward(hub, att.Sub, gen) })
}

// sendFeed queues a frame of attachment gen, unless the phone has since
// attached elsewhere or let go.
func (c *conn) sendFeed(gen uint64, f Frame) (current, sent bool) {
	c.feed.Lock()
	defer c.feed.Unlock()
	if c.gen != gen {
		return false, false
	}
	return true, c.send(f)
}

// forward copies one subscription to the phone until it ends.
func (c *conn) forward(hub *Hub, sub *Subscription, gen uint64) {
	for ev := range sub.Events() {
		e := ev
		if current, sent := c.sendFeed(gen, Frame{Type: FrameEvent, Repo: hub.Repo(), Event: &e}); !current || !sent {
			return
		}
	}
	c.feed.Lock()
	defer c.feed.Unlock()
	if c.gen != gen {
		// The phone moved to another workspace; this feed was let go.
		return
	}
	c.gen++
	c.mu.Lock()
	c.hub, c.sub = nil, nil
	c.mu.Unlock()
	if isDone(hub) {
		c.send(Frame{Type: FrameError, Repo: hub.Repo(), Code: CodeStopped, Message: ErrClosed.Error()})
		return
	}
	c.send(Frame{Type: FrameError, Repo: hub.Repo(), Code: CodeResync, Message: "catching up"})
}
