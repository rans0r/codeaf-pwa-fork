package route

import (
	"strings"
	"testing"
)

// A rule may send work to a folder on this computer, so Jira tickets reach a
// checkout whose origin is on Bitbucket, which the factory names by folder
// rather than by a GitHub owner/name.
func TestARuleMaySendWorkToAFolder(t *testing.T) {
	rules, err := Clean([]Rule{{Name: "fl", When: Match{JiraProjects: []string{"FL"}}, Then: Action{Repo: " /Users/me/code/widget ", Start: "ask"}}})
	if err != nil {
		t.Fatalf("Clean = %v", err)
	}
	if got := rules[0].Then.Repo; got != "/Users/me/code/widget" {
		t.Fatalf("then repo = %q", got)
	}
	if _, err := Clean([]Rule{{Name: "bad", Then: Action{Repo: "code/widget/extra", Start: "ask"}}}); err == nil || !strings.Contains(err.Error(), "owner/name") {
		t.Fatalf("a relative three-part repo = %v, want a refusal naming owner/name", err)
	}
}
