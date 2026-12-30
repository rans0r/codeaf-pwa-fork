package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Agent-Field/codeaf/internal/connect"
	"github.com/Agent-Field/codeaf/internal/factory"
	factorybitbucket "github.com/Agent-Field/codeaf/internal/factory/bitbucket"
	"github.com/Agent-Field/codeaf/internal/factory/inbox"
	"github.com/Agent-Field/codeaf/internal/factory/store"
	"github.com/Agent-Field/codeaf/internal/factory/watch"
)

// factoryBitbucketConnect proves an email and API token with Bitbucket and
// keeps them as the Bitbucket connector, answering whose they are. It is a
// seam so a test reaches no Bitbucket.
var factoryBitbucketConnect = func(ctx context.Context, profileDir, email, token string) (string, error) {
	m, err := connect.NewManager(profileDir, nil)
	if err != nil {
		return "", err
	}
	key := token
	if email != "" {
		key = email + ":" + token
	}
	if _, err := m.ConnectKey(ctx, connect.BitbucketID, key); err != nil {
		var failure *connect.KeyFailure
		if errors.As(err, &failure) {
			return "", errors.New(failure.Words)
		}
		return "", err
	}
	client, err := m.Client(ctx, connect.BitbucketID)
	if err != nil {
		return "", nil
	}
	user, err := factorybitbucket.Over(client).Me(ctx)
	if err != nil {
		return "", nil
	}
	return firstNonEmptyString(user.Nickname, user.DisplayName), nil
}

// factoryBitbucketClient is the client the Bitbucket connector signs, nil
// while Bitbucket is not connected. It is a seam so a test reaches no Bitbucket.
var factoryBitbucketClient = func(ctx context.Context, profileDir string) *http.Client {
	m, err := connect.NewManager(profileDir, nil)
	if err != nil || !m.Connected(connect.BitbucketID) {
		return nil
	}
	client, err := m.Client(ctx, connect.BitbucketID)
	if err != nil {
		return nil
	}
	return client
}

// runFactoryBitbucket is `codeaf factory bitbucket connect|status|disconnect`:
// the Bitbucket connector from the terminal, the same one Settings ›
// Connectors › Bitbucket keeps (internal/connect/bitbucket.go), which the
// Factory opens its Bitbucket pull requests with.
//
// THE TOKEN IS READ FROM STDIN, never from an argument, so it is not left in a
// shell's history or in the process list. Bitbucket is asked to accept it
// before it is kept, so a token Bitbucket refuses is never kept.
func runFactoryBitbucket(ctx context.Context, profileDir string, args []string) error {
	verb := ""
	if len(args) > 0 {
		verb, args = args[0], args[1:]
	}
	switch verb {
	case "connect":
		flags := commandFlags("factory bitbucket connect")
		email := flags.String("email", "", "the Atlassian account's email; optional, the token alone is enough")
		if err := parseCommandFlags(flags, args); err != nil {
			return err
		}
		address := strings.TrimSpace(*email)
		if flags.NArg() != 0 || strings.ContainsAny(address, ": ") {
			return wrongCall("codeaf factory bitbucket connect [--email <address>], with the API token on stdin")
		}
		token, err := readConnectionKey()
		if err != nil {
			return err
		}
		if token == "" {
			return wrongCall("no API token was given on stdin")
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		who, err := factoryBitbucketConnect(ctx, profileDir, address, token)
		if err != nil {
			return fmt.Errorf("bitbucket did not connect · %s", strings.ReplaceAll(err.Error(), token, "…"))
		}
		fmt.Fprintf(usageOut, "bitbucket is connected · %s · factory pull requests on bitbucket.org open as this account\n", firstNonEmptyString(who, address, "your API token"))
		return nil
	case "status":
		if len(args) != 0 {
			return wrongCall("codeaf factory bitbucket status takes no arguments")
		}
		m, err := connect.NewManager(profileDir, nil)
		if err != nil {
			return err
		}
		if !m.Connected(connect.BitbucketID) {
			fmt.Fprintln(usageOut, "bitbucket · not connected · codeaf factory bitbucket connect, or Settings › Connectors › Bitbucket")
			return nil
		}
		fmt.Fprintln(usageOut, "bitbucket · connected")
		return nil
	case "disconnect":
		if len(args) != 0 {
			return wrongCall("codeaf factory bitbucket disconnect takes no arguments")
		}
		m, err := connect.NewManager(profileDir, nil)
		if err != nil {
			return err
		}
		if err := m.Disconnect(connect.BitbucketID); err != nil {
			return err
		}
		fmt.Fprintln(usageOut, "bitbucket is disconnected")
		return nil
	}
	return wrongCall("use codeaf factory bitbucket connect, status or disconnect")
}

// followBitbucket follows the factory's pull requests on Bitbucket until ctx
// ends, once every `every` ([factorybitbucket.FollowOpened]), so a merge, a
// close, a check or a review made on Bitbucket reaches its job as GitHub's do
// after each GitHub poll. The same pass reads every watch over Bitbucket pull
// requests ([factorybitbucket.PullsFeed]), filing the jobs it asks for. With
// no Bitbucket account connected here a pass reads nothing, and connecting
// one is noticed at the next pass.
func followBitbucket(ctx context.Context, st *store.Store, profileDir string, every time.Duration) {
	failing := map[string]int{}
	for {
		if client := factoryBitbucketClient(ctx, profileDir); client != nil {
			api := factorybitbucket.Over(client)
			_ = factorybitbucket.FollowOpened(ctx, factorybitbucket.NewSource(api, nil), st)
			readBitbucketWatches(ctx, st, api, failing)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// readBitbucketWatches runs one pass of every watch over Bitbucket pull
// requests that is not paused. A watch whose read keeps failing is read less
// often, up to every tenth pass, so a token without a scope it needs is not
// asked every minute; its source's trouble line says what is wrong.
func readBitbucketWatches(ctx context.Context, st *store.Store, api *factorybitbucket.Client, failing map[string]int) {
	watches, err := st.Watches()
	if err != nil {
		return
	}
	repos := watchedBitbucketRepos(st)
	watched := func(repo string) bool {
		return slices.ContainsFunc(repos, func(r string) bool { return strings.EqualFold(r, repo) })
	}
	for _, w := range watches {
		if w.Paused || w.Source != watch.SourceBitbucketPulls {
			continue
		}
		if n := failing[w.ID]; n > 0 && n%10 != 0 {
			failing[w.ID]++
			continue
		}
		feed := &factorybitbucket.PullsFeed{API: api, Watch: w, Watched: watched}
		if _, err := inbox.PollOnce(ctx, feed, st, "", time.Now); err != nil {
			failing[w.ID]++
		} else {
			delete(failing, w.ID)
		}
	}
}

// watchedBitbucketRepos are the watched repositories recorded as Bitbucket's.
func watchedBitbucketRepos(st *store.Store) []string {
	repos, err := st.Repos()
	if err != nil {
		return nil
	}
	var out []string
	for _, r := range repos {
		if st.RepoForge(r) == factory.ForgeBitbucket {
			out = append(out, r)
		}
	}
	return out
}
