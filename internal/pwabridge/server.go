package pwabridge

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/coder/websocket"
)

// LoginHeader is the header `tailscale serve` sets to the tailnet login of
// whoever made the request. It can be trusted only because the bridge listens
// on loopback, where nothing but the local tailscaled reaches it.
const LoginHeader = "Tailscale-User-Login"

// ServerConfig is everything the HTTP side needs.
type ServerConfig struct {
	Registry *Registry
	// Static is the built app (the codeaf-pwa-ui dist folder). Nil serves the
	// API alone.
	Static fs.FS
	// Logins are the tailnet logins allowed in. With none, nobody is,
	// unless AnyLogin says otherwise.
	Logins []string
	// AnyLogin lets every request in, with or without a tailnet login. It
	// is only safe when nothing but you can reach the port.
	AnyLogin bool
	// Origins are extra hosts a page may open the WebSocket from, for a
	// proxy that does not keep the Host the phone asked for. The bridge's
	// own host is always allowed.
	Origins []string
	// Base is the context every WebSocket lives under. Cancelling it, as a
	// shutdown does, closes them all.
	Base    context.Context
	Log     *slog.Logger
	Version string
}

// Handler is the bridge's whole HTTP surface.
func Handler(cfg ServerConfig) http.Handler {
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	base := cfg.Base
	if base == nil {
		base = context.Background()
	}
	gate := func(next http.Handler) http.Handler { return allow(cfg, log, next) }
	mux := http.NewServeMux()
	// Health answers without a login, for a probe on the workstation, so it
	// says no more than that the bridge is up.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"ok": true, "version": cfg.Version})
	})
	mux.Handle("GET /api/repos", gate(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, cfg.Registry.List())
	})))
	mux.Handle("GET /ws", gate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Accept's own check refuses a browser whose Origin is not this
		// host or one of Origins, so a page on another site cannot drive
		// the bridge with the phone's tailnet identity.
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			CompressionMode: websocket.CompressionContextTakeover,
			OriginPatterns:  cfg.Origins,
		})
		if err != nil {
			log.Info("websocket refused", "err", err)
			return
		}
		login := loginOf(r)
		log.Info("phone connected", "login", login, "remote", r.RemoteAddr)
		serveConn(base, ws, cfg.Registry, log, login)
		log.Info("phone disconnected", "login", login)
	})))
	if cfg.Static != nil {
		mux.Handle("GET /", gate(static(cfg.Static)))
	}
	return headers(mux)
}

// allow lets a request through when its tailnet login is on the list, or
// when the bridge was told to let anyone in.
func allow(cfg ServerConfig, log *slog.Logger, next http.Handler) http.Handler {
	if cfg.AnyLogin {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		login := loginOf(r)
		if login == "" || !slices.ContainsFunc(cfg.Logins, func(l string) bool { return strings.EqualFold(l, login) }) {
			log.Warn("login refused", "login", login, "path", r.URL.Path)
			http.Error(w, "this tailnet login is not allowed here", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// loginOf is the request's tailnet login. Tailscale encodes a login that is
// not plain ASCII as an RFC 2047 word, so it is decoded before comparing.
func loginOf(r *http.Request) string {
	raw := r.Header.Get(LoginHeader)
	words := new(mime.WordDecoder)
	if login, err := words.DecodeHeader(raw); err == nil {
		return login
	}
	return raw
}

// headers sets what every response carries.
func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; object-src 'none'")
		next.ServeHTTP(w, r)
	})
}

// static serves the built app. Anything without a file behind it is the
// app's own route and gets index.html. The files that decide which build a
// phone runs are never cached; hashed assets are cached for good.
func static(root fs.FS) http.Handler {
	files := http.FileServerFS(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name == "" {
			name = "index.html"
		}
		info, err := fs.Stat(root, name)
		switch {
		case err == nil && info.IsDir():
			// No folder listings: a folder is one of the app's routes.
			name = "index.html"
		case err != nil:
			if !errors.Is(err, fs.ErrNotExist) || path.Ext(name) != "" {
				http.NotFound(w, r)
				return
			}
			name = "index.html"
		}
		switch {
		case strings.HasPrefix(name, "assets/"):
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		default:
			w.Header().Set("Cache-Control", "no-cache")
		}
		if name == "index.html" {
			// FileServer would redirect /index.html to /, so the file is
			// served directly.
			http.ServeFileFS(w, r, root, "index.html")
			return
		}
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/" + name
		files.ServeHTTP(w, r2)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}
