package bitbucket

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/Agent-Field/codeaf/internal/gitpolicy"
)

// ErrClone is a clone neither way of reaching Bitbucket could make.
var ErrClone = errors.New("Clone failed; check that git on this computer can reach this Bitbucket repository, then try again")

// SSHHost is where Bitbucket Cloud takes ssh connections. It moved there from
// bitbucket.org, which now refuses every ssh connection with a notice, so a
// clone over the old host can never succeed.
const SSHHost = "ssh.bitbucket.org"

// Clone clones repo (workspace/slug) into dir with the person's own git:
// HTTPS through their credential helper first, then SSH with their keys.
// Neither may ask a question, since nobody is at a terminal to answer it
// ([gitpolicy.NoPrompt]); the person's own core.sshCommand is kept.
//
// NO TOKEN IS HANDED TO GIT. Pushing is the person's own git too, so a clone
// that works is a checkout the factory can publish from.
func Clone(ctx context.Context, repo, dir string) error {
	var said []string
	for _, try := range []struct{ way, remote string }{
		{"https", "https://bitbucket.org/" + repo + ".git"},
		{"ssh", "git@" + SSHHost + ":" + repo + ".git"},
	} {
		var stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, "git", gitpolicy.WithoutAutoMaintenance("clone", "--", try.remote, dir)...)
		cmd.Env = gitpolicy.NoPrompt(os.Environ())
		cmd.Stderr = &stderr
		cmd.WaitDelay = 5 * time.Second
		if cmd.Run() == nil {
			return nil
		}
		if line := gitSaid(stderr.String()); line != "" {
			said = append(said, "over "+try.way+" git said: "+line)
		}
		// A failed clone can leave a partial folder behind, which the next
		// try would refuse to clone into.
		_ = os.RemoveAll(dir)
	}
	if len(said) == 0 {
		return ErrClone
	}
	// Git's own words are the only thing that tells a person which of a
	// missing credential, a key Bitbucket refused or a moved host stopped it.
	return fmt.Errorf("%w · %s", ErrClone, strings.Join(said, " · "))
}

// gitSaid is the first line of a failed clone's stderr that names a cause:
// not git's progress line, and not the declined question NoPrompt arranges,
// which every https clone without a stored credential prints first.
func gitSaid(stderr string) string {
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "Cloning into") || strings.Contains(line, "askpass") {
			continue
		}
		return strings.TrimPrefix(line, "fatal: ")
	}
	return ""
}
