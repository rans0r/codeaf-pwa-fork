package pwabridge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/Agent-Field/codeaf/internal/guard"
)

// Opener opens one workspace's conversation. cmd/codeaf passes the same dial
// the terminal uses, so the phone and the terminal share one engine.
type Opener func(ctx context.Context, repo string) (Engine, error)

// RegistryConfig says which workspaces a phone may open.
type RegistryConfig struct {
	// Repos are workspaces named one by one.
	Repos []string
	// Roots are folders whose child folders holding a .git are offered too.
	Roots []string
	// Idle is how long a conversation with no phone attached stays open.
	// Zero keeps them open until the bridge stops.
	Idle time.Duration
	Open Opener
}

// Registry opens a hub per workspace on first attach and closes it when no
// phone has looked at it for a while. Closing it only lets go of this
// bridge's window; the engine on the workstation keeps the conversation.
type Registry struct {
	cfg RegistryConfig

	mu      sync.Mutex
	hubs    map[string]*Hub
	seen    map[string]time.Time
	opening map[string]chan struct{}
	stop    chan struct{}
	stopped bool
}

// ErrNotOffered is the answer for a workspace the bridge was not told about.
var ErrNotOffered = errors.New("that folder is not one this bridge offers")

// NewRegistry makes a registry. Call Close to let every conversation go.
func NewRegistry(cfg RegistryConfig) *Registry {
	r := &Registry{
		cfg:     cfg,
		hubs:    map[string]*Hub{},
		seen:    map[string]time.Time{},
		opening: map[string]chan struct{}{},
		stop:    make(chan struct{}),
	}
	if cfg.Idle > 0 {
		guard.Go("pwabridge.reaper", r.reap)
	}
	return r
}

// List is every workspace a phone may open, sorted by name.
func (r *Registry) List() []Repo {
	paths := r.offered()
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Repo, 0, len(paths))
	for _, p := range paths {
		repo := Repo{Path: p, Name: filepath.Base(p)}
		if h, ok := r.hubs[p]; ok && !isDone(h) {
			repo.Open = true
			repo.Title = h.Title()
		}
		out = append(out, repo)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Path < out[j].Path
	})
	return out
}

// offered is the workspace paths, read fresh so a new clone under a root
// shows up without a restart.
func (r *Registry) offered() []string {
	set := map[string]struct{}{}
	for _, p := range r.cfg.Repos {
		if abs, err := filepath.Abs(p); err == nil {
			set[filepath.Clean(abs)] = struct{}{}
		}
	}
	for _, root := range r.cfg.Roots {
		abs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		children, err := os.ReadDir(abs)
		if err != nil {
			continue
		}
		for _, c := range children {
			if !c.IsDir() {
				continue
			}
			dir := filepath.Join(abs, c.Name())
			if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
				set[dir] = struct{}{}
			}
		}
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// allowed is the cleaned path when the registry offers it.
func (r *Registry) allowed(repo string) (string, bool) {
	if repo == "" || !filepath.IsAbs(repo) {
		return "", false
	}
	clean := filepath.Clean(repo)
	for _, p := range r.offered() {
		if p == clean {
			return clean, true
		}
	}
	return "", false
}

// Get is the hub for a workspace, opening its conversation if this bridge
// has none open.
func (r *Registry) Get(ctx context.Context, repo string) (*Hub, error) {
	path, ok := r.allowed(repo)
	if !ok {
		return nil, ErrNotOffered
	}
	for {
		r.mu.Lock()
		if r.stopped {
			r.mu.Unlock()
			return nil, ErrClosed
		}
		if h, ok := r.hubs[path]; ok && !isDone(h) {
			r.seen[path] = time.Now()
			r.mu.Unlock()
			return h, nil
		}
		if wait, busy := r.opening[path]; busy {
			r.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		done := make(chan struct{})
		r.opening[path] = done
		r.mu.Unlock()

		h, err := r.openHub(ctx, path)

		r.mu.Lock()
		delete(r.opening, path)
		close(done)
		if err == nil {
			if r.stopped {
				r.mu.Unlock()
				_ = h.Close()
				return nil, ErrClosed
			}
			r.hubs[path] = h
			r.seen[path] = time.Now()
		}
		r.mu.Unlock()
		return h, err
	}
}

func (r *Registry) openHub(ctx context.Context, path string) (*Hub, error) {
	eng, err := r.cfg.Open(ctx, path)
	if err != nil {
		return nil, err
	}
	h, err := NewHub(ctx, path, eng)
	if err != nil {
		_ = eng.Close()
		return nil, err
	}
	guard.Go("pwabridge.pump", h.Pump)
	return h, nil
}

// Open is how many conversations the bridge holds right now.
func (r *Registry) Open() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, h := range r.hubs {
		if !isDone(h) {
			n++
		}
	}
	return n
}

// reapEvery is how often idle conversations are looked for.
const reapEvery = time.Minute

func (r *Registry) reap() {
	tick := time.NewTicker(reapEvery)
	defer tick.Stop()
	for {
		select {
		case <-r.stop:
			return
		case now := <-tick.C:
			r.reapAt(now)
		}
	}
}

// reapAt closes hubs nobody has watched for cfg.Idle as of now.
func (r *Registry) reapAt(now time.Time) {
	r.mu.Lock()
	var idle []*Hub
	for path, h := range r.hubs {
		if isDone(h) {
			delete(r.hubs, path)
			delete(r.seen, path)
			continue
		}
		if h.Watchers() > 0 {
			r.seen[path] = now
			continue
		}
		if now.Sub(r.seen[path]) >= r.cfg.Idle {
			idle = append(idle, h)
			delete(r.hubs, path)
			delete(r.seen, path)
		}
	}
	r.mu.Unlock()
	for _, h := range idle {
		_ = h.Close()
	}
}

// Close lets every conversation go.
func (r *Registry) Close() {
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return
	}
	r.stopped = true
	close(r.stop)
	hubs := r.hubs
	r.hubs = map[string]*Hub{}
	r.mu.Unlock()
	for _, h := range hubs {
		_ = h.Close()
		<-h.Done()
	}
}

func isDone(h *Hub) bool {
	select {
	case <-h.Done():
		return true
	default:
		return false
	}
}
