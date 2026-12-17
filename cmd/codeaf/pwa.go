package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Agent-Field/codeaf/internal/guard"
	"github.com/Agent-Field/codeaf/internal/pwabridge"
	"github.com/Agent-Field/codeaf/internal/remote"
)

// `codeaf pwa` serves the phone app and a WebSocket bridge to this machine's
// conversations on localhost, for `tailscale serve` to put on the tailnet. It
// opens each workspace through the same engine host a terminal window uses,
// so the phone and the terminal are two windows on one conversation.

// listFlag is a flag that may be given more than once, or once with commas.
type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }

func (l *listFlag) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		if part = strings.TrimSpace(part); part != "" {
			*l = append(*l, part)
		}
	}
	return nil
}

func runPWA(args []string) error {
	flags := commandFlags("pwa")
	listen := flags.String("listen", "127.0.0.1:8443", "loopback address to serve on; tailscale serve forwards the tailnet to it")
	static := flags.String("static", "", "folder holding the built phone app (codeaf-pwa-ui's dist); empty serves the bridge alone")
	idle := flags.Duration("idle", 30*time.Minute, "let go of a conversation no phone has looked at for this long; 0 keeps it")
	format := flags.String("log", "text", "log format: text or json")
	anyLogin := flags.Bool("allow-any-login", false, "let in every request that reaches the port, with or without a tailnet login; only for a port nothing else can reach")
	var repos, roots, logins, origins listFlag
	flags.Var(&repos, "repo", "a workspace the phone may open (repeatable); the default is the git repository you are in")
	flags.Var(&roots, "root", "a folder whose git repositories the phone may open (repeatable)")
	flags.Var(&logins, "allow-login", "a tailnet login allowed in, such as you@example.com (repeatable); required unless --allow-any-login")
	flags.Var(&origins, "origin", "another host the app may be opened from, for a proxy that rewrites Host (repeatable)")
	if err := parseCommandFlags(flags, args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return wrongCall("codeaf pwa takes flags only; see codeaf pwa --help")
	}
	if err := loopbackOnly(*listen); err != nil {
		return wrongCall(err.Error())
	}
	if len(logins) == 0 && !*anyLogin {
		return wrongCall("codeaf pwa needs --allow-login with your tailnet login, so only you can drive this machine from a phone")
	}
	if len(repos) == 0 && len(roots) == 0 {
		here, nowhere := v3Workspace(v3LaunchDir(), "")
		if nowhere {
			return wrongCall("codeaf pwa was started outside any project; name one with --repo or a folder of them with --root")
		}
		repos = append(repos, here)
	}

	var handler slog.Handler = slog.NewTextHandler(os.Stderr, nil)
	if *format == "json" {
		handler = slog.NewJSONHandler(os.Stderr, nil)
	}
	log := slog.New(handler)

	reg := pwabridge.NewRegistry(pwabridge.RegistryConfig{
		Repos: repos,
		Roots: roots,
		Idle:  *idle,
		Open:  openPWAWorkspace,
	})
	defer reg.Close()

	// Every phone's socket lives under base, so a shutdown closes them
	// cleanly instead of leaving them to the process's exit.
	base, closeSockets := context.WithCancel(context.Background())
	defer closeSockets()
	cfg := pwabridge.ServerConfig{
		Registry: reg,
		Logins:   logins,
		AnyLogin: *anyLogin,
		Origins:  origins,
		Base:     base,
		Log:      log,
		Version:  resolvedVersion(),
	}
	if *static != "" {
		info, err := os.Stat(*static)
		if err != nil || !info.IsDir() {
			return wrongCall(fmt.Sprintf("--static %s is not a folder; point it at the app's built dist folder", *static))
		}
		cfg.Static = os.DirFS(*static)
	}
	if *anyLogin {
		log.Warn("--allow-any-login: anyone who can reach this port is let in")
	}

	srv := &http.Server{
		Addr:              *listen,
		Handler:           pwabridge.Handler(cfg),
		ReadHeaderTimeout: 10 * time.Second,
	}
	srv.RegisterOnShutdown(closeSockets)
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	log.Info("serving the phone app", "listen", ln.Addr().String(), "repos", len(reg.List()), "static", *static)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	served := make(chan error, 1)
	guard.Go("pwa.serve", func() { served <- srv.Serve(ln) })
	select {
	case err := <-served:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}
	log.Info("stopping")
	shut, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	return srv.Shutdown(shut)
}

// openPWAWorkspace dials a workspace's engine host, starting one when none is
// running, exactly as a terminal window in that folder would.
func openPWAWorkspace(_ context.Context, repo string) (pwabridge.Engine, error) {
	link := &localLink{workspace: repo}
	// Back says this window is not asking for the keyboard just by arriving;
	// a person typing in a terminal keeps it until they send from the phone.
	hello := remote.Hello{Workspace: repo, Surface: "phone", Back: true}
	client, err := remote.Roam("", hello, remote.Roaming{Dial: link.dial})
	if err != nil {
		return nil, err
	}
	eng, err := pwabridge.OpenRemote(client)
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	return eng, nil
}

// loopbackOnly refuses any address but loopback. The tailnet login header is
// trusted only because nothing but the local tailscaled can reach the port.
func loopbackOnly(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("--listen %s is not host:port", addr)
	}
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("--listen %s is not a loopback address; serve on 127.0.0.1 and let `tailscale serve` carry it to the tailnet", addr)
}
