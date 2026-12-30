package bitbucket

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// redirectGit points git's remote addresses at local paths for this test, the
// way a person's url.<base>.insteadOf would, so no clone reaches the network.
func redirectGit(t *testing.T, to map[string]string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_COUNT", strconv.Itoa(len(to)))
	i := 0
	for remote, path := range to {
		t.Setenv("GIT_CONFIG_KEY_"+strconv.Itoa(i), "url."+path+".insteadOf")
		t.Setenv("GIT_CONFIG_VALUE_"+strconv.Itoa(i), remote)
		i++
	}
}

func bareRepo(t *testing.T) string {
	t.Helper()
	work := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "one"}} {
		if out, err := exec.Command("git", append([]string{"-C", work}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	bare := filepath.Join(t.TempDir(), "widget.git")
	if out, err := exec.Command("git", "clone", "-q", "--bare", work, bare).CombinedOutput(); err != nil {
		t.Fatalf("bare clone: %v %s", err, out)
	}
	return bare
}

// Bitbucket Cloud moved ssh to ssh.bitbucket.org; the old host answers every
// ssh connection with a refusal, so a clone over it can never succeed.
func TestCloneReachesBitbucketsSSHHost(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	redirectGit(t, map[string]string{
		"https://bitbucket.org/acme/widget.git": missing,
		"git@bitbucket.org:acme/widget.git":     missing,
		"git@ssh.bitbucket.org:acme/widget.git": bareRepo(t),
	})
	dir := filepath.Join(t.TempDir(), "widget")
	if err := Clone(context.Background(), "acme/widget", dir); err != nil {
		t.Fatalf("Clone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		t.Fatalf("no checkout: %v", err)
	}
}

func TestAFailedCloneSaysWhatGitSaid(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	redirectGit(t, map[string]string{
		"https://bitbucket.org/acme/widget.git": missing,
		"git@ssh.bitbucket.org:acme/widget.git": missing,
	})
	err := Clone(context.Background(), "acme/widget", filepath.Join(t.TempDir(), "widget"))
	if !errors.Is(err, ErrClone) {
		t.Fatalf("Clone error = %v, want ErrClone", err)
	}
	if msg := err.Error(); !strings.Contains(msg, "over ssh git said: '") || !strings.Contains(msg, "does not appear to be a git repository") {
		t.Fatalf("Clone error = %q, want git's own words", err)
	}
}
