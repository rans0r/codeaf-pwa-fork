package factory

import (
	"os/exec"
	"testing"
)

func gitFolder(t *testing.T, origin string) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", origin}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return dir
}

func TestOnlyAFolderJobWhoseOriginIsOnBitbucketPublishesThere(t *testing.T) {
	bitbucket := gitFolder(t, "git@bitbucket.org:acme/widget.git")
	github := gitFolder(t, "https://github.com/acme/widget.git")
	for _, c := range []struct {
		name string
		it   Item
		want bool
	}{
		{"bitbucket folder", Item{Repo: bitbucket}, true},
		{"github folder", Item{Repo: github}, false},
		{"repository job", Item{Repo: "acme/widget"}, false},
		{"bitbucket folder with a PR already", Item{Repo: bitbucket, PullRequest: &PullRequest{Number: 3}}, true},
	} {
		if got := FolderOnBitbucket(c.it); got != c.want {
			t.Errorf("%s: FolderOnBitbucket = %v, want %v", c.name, got, c.want)
		}
	}
}
