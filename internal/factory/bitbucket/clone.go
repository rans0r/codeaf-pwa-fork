package bitbucket

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"time"

	"github.com/Agent-Field/codeaf/internal/gitpolicy"
)

// ErrClone is a clone neither way of reaching Bitbucket could make.
var ErrClone = errors.New("Clone failed; check that git on this computer can reach this Bitbucket repository, then try again")

// Clone clones repo (workspace/slug) into dir with the person's own git:
// HTTPS through their credential helper first, then SSH with their keys.
// Neither may ask a question, since nobody is at a terminal to answer it
// ([gitpolicy.NoPrompt]); the person's own core.sshCommand is kept.
//
// NO TOKEN IS HANDED TO GIT. Pushing is the person's own git too, so a clone
// that works is a checkout the factory can publish from.
func Clone(ctx context.Context, repo, dir string) error {
	for _, remote := range []string{"https://bitbucket.org/" + repo + ".git", "git@bitbucket.org:" + repo + ".git"} {
		cmd := exec.CommandContext(ctx, "git", gitpolicy.WithoutAutoMaintenance("clone", "--", remote, dir)...)
		cmd.Env = gitpolicy.NoPrompt(os.Environ())
		cmd.WaitDelay = 5 * time.Second
		if cmd.Run() == nil {
			return nil
		}
		// A failed clone can leave a partial folder behind, which the next
		// try would refuse to clone into.
		_ = os.RemoveAll(dir)
	}
	return ErrClone
}
