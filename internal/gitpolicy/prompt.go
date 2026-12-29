package gitpolicy

import (
	"os/exec"
	"slices"
	"strings"
	"sync"
)

// NoPrompt is env for a git codeaf starts where nobody can answer a question.
// Git is told never to prompt, and ssh, which git starts for an ssh remote and
// which asks on the terminal for a key's passphrase or an unknown host key, is
// sent to an askpass that always declines (SSH_ASKPASS_REQUIRE=force), so the
// question fails at once in ssh's own words instead of holding the command.
//
// This leaves which ssh runs, and with which key, to the person: overriding
// GIT_SSH_COMMAND would silently drop their core.sshCommand. A person who set
// their own SSH_ASKPASS keeps it.
func NoPrompt(env []string) []string {
	out := append(slices.Clip(env), "GIT_TERMINAL_PROMPT=0")
	for _, kv := range env {
		if strings.HasPrefix(kv, "SSH_ASKPASS=") {
			return out
		}
	}
	if decline := declineAskpass(); decline != "" {
		out = append(out, "SSH_ASKPASS="+decline, "SSH_ASKPASS_REQUIRE=force")
	}
	return out
}

// declineAskpass is a program that answers no question: false(1).
var declineAskpass = sync.OnceValue(func() string {
	path, err := exec.LookPath("false")
	if err != nil {
		return ""
	}
	return path
})
