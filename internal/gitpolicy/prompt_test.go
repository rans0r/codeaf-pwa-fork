package gitpolicy

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A GIT CODEAF STARTS NEVER WAITS ON A PROMPT, AND STILL USES THE PERSON'S OWN
// SSH. Their core.sshCommand (a chosen key, say) is what runs, and that ssh is
// told to take any passphrase or host-key question from an askpass that says
// no, so a push nobody can answer fails in git's words instead of hanging.
func TestGitAsksNothingAndKeepsThePersonsSSHCommand(t *testing.T) {
	dir := t.TempDir()
	seen := filepath.Join(dir, "seen")
	fake := filepath.Join(dir, "my-ssh")
	script := "#!/bin/sh\necho \"$SSH_ASKPASS_REQUIRE $SSH_ASKPASS\" > " + seen + "\nexit 1\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(dir, "gitconfig")
	if err := os.WriteFile(global, []byte("[core]\n\tsshCommand = "+fake+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_CONFIG_GLOBAL=" + global, "GIT_CONFIG_NOSYSTEM=1"}
	cmd := exec.Command("git", "ls-remote", "git@bitbucket.org:acme/widget.git")
	cmd.Env = NoPrompt(env)
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("ls-remote through a failing ssh succeeded: %s", out)
	}
	got, err := os.ReadFile(seen)
	if err != nil {
		t.Fatalf("the person's core.sshCommand never ran: %v", err)
	}
	fields := strings.Fields(string(got))
	if len(fields) != 2 || fields[0] != "force" || fields[1] == "" {
		t.Fatalf("ssh saw SSH_ASKPASS_REQUIRE/SSH_ASKPASS = %q, want force and an askpass", got)
	}
	if !has(NoPrompt(nil), "GIT_TERMINAL_PROMPT=0") {
		t.Fatal("git itself must be told not to prompt")
	}
}

// A person who chose their own askpass keeps it.
func TestAPersonsOwnAskpassIsKept(t *testing.T) {
	env := NoPrompt([]string{"SSH_ASKPASS=/opt/mine"})
	if !has(env, "SSH_ASKPASS=/opt/mine") || has(env, "SSH_ASKPASS_REQUIRE=force") {
		t.Fatalf("env = %v, want the person's askpass left alone", env)
	}
}

func has(env []string, kv string) bool {
	for _, e := range env {
		if e == kv {
			return true
		}
	}
	return false
}
