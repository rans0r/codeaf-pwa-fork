package github_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	factorygithub "github.com/Agent-Field/codeaf/internal/factory/github"
	"github.com/Agent-Field/codeaf/internal/factory/pipeline"
)

// A BITBUCKET REPOSITORY'S PIPELINE IS ITS CHECKOUT'S, NEVER GITHUB'S. Asked
// of GitHub by its owner/name, a missing repository reads as "no file" (and
// the checked-in file is ignored), and a GitHub repository of the same name
// that someone else owns would set the rules for the person's jobs.
func TestABitbucketRepositorysPipelineIsReadFromItsCheckout(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, pipeline.RepoFile)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, pipeline.RepoFile), []byte("start:\n  labels: [bb-ready]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "pipeline"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	asked := false
	loader := factorygithub.NewPipelineLoader(func(context.Context) factorygithub.PipelineAPI { asked = true; return nil }).
		ReadLocally(func(repo string) bool { return repo == "team/api" })
	f, err := loader.Load(context.Background(), "team/api", dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if asked {
		t.Fatal("GitHub was asked for a Bitbucket repository's pipeline")
	}
	if f.Source != pipeline.SourceFile || len(f.Start.Labels) != 1 || f.Start.Labels[0] != "bb-ready" {
		t.Fatalf("pipeline = source %q start %+v, want the checkout's file", f.Source, f.Start)
	}
}
