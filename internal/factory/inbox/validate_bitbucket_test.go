package inbox

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/store"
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

// ONLY A WATCH FILES UNDER ITS OWN SOURCE, and a job it files starts on the
// watch's steps rather than the repository's, which write a change.
func TestOnlyAWatchFilesUnderItsSourceAndItsJobRunsItsSteps(t *testing.T) {
	stamp := &factory.WatchJob{ID: "0a1b2c3d", Publish: factory.PublishLineComments,
		Stages: []factory.Stage{{Name: "critique", Kind: factory.StageChat, Ask: "review it", Until: factory.UntilDone, On: true}, {Name: "proof", Kind: factory.StageChat, Ask: "show each claim", Until: factory.UntilProven, On: true, Fixed: true}},
		Pull:   &factory.PullTarget{Repo: "my_team/api", Number: 7, Commit: "0123456789ab"}}
	key := factory.PullKey("my_team/api", 7, "0123456789ab")
	for _, e := range []Entry{
		{Source: "watch:0a1b2c3d", ExternalID: key, Title: "Review PR #7"},
		{Source: "watch:ffffffff", ExternalID: key, Title: "Review PR #7", Watch: stamp},
	} {
		if _, err := Validate(e); err == nil || !strings.Contains(err.Error(), "factory's own") {
			t.Fatalf("%s filed under a watch's source: %v", e.Source, err)
		}
	}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	res, err := Add(context.Background(), st, Entry{Source: "watch:0a1b2c3d", ExternalID: key, Title: "Review PR #7", Repo: "my_team/api", Trust: factory.TierCollab, Watch: stamp}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	it, err := st.Get(res.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !factory.ReviewJob(it) || len(it.Stages) != 2 || it.Stages[0].Name != "critique" || it.Stages[1].Name != "proof" {
		t.Fatalf("filed %v with stages %+v", factory.ReviewJob(it), it.Stages)
	}
}
