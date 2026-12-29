package inbox

import (
	"strings"
	"testing"
)

// AN ENTRY MAY NAME A BITBUCKET REPOSITORY, whose workspace may hold an
// underscore GitHub's owners never do, and may not claim to be Bitbucket: a
// job whose origin is the factory's own host would be taken for one that host
// reported.
func TestAnEntryMayNameABitbucketRepositoryButNotClaimToBeBitbucket(t *testing.T) {
	e, err := Validate(Entry{Source: "jira", ExternalID: "WID-7", Title: "Fix login", Repo: "my_team/api-server"})
	if err != nil || e.Repo != "my_team/api-server" {
		t.Fatalf("a Bitbucket repository was refused: %+v %v", e, err)
	}
	if _, err := Validate(Entry{Source: "bitbucket", ExternalID: "1", Title: "x"}); err == nil || !strings.Contains(err.Error(), "factory's own") {
		t.Fatalf("an entry claimed to be Bitbucket: %v", err)
	}
}
