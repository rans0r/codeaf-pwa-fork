package bitbucket

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/inbox"
	"github.com/Agent-Field/codeaf/internal/factory/lease"
	"github.com/Agent-Field/codeaf/internal/factory/record"
	"github.com/Agent-Field/codeaf/internal/factory/store"
)

// FollowOpened reads again every pull request the factory opened on
// Bitbucket and writes what changed onto its job, the way GitHub's are
// followed after each GitHub poll (factory/github's followOpened): its
// checks, reviews and draft state, a merge or a close made on Bitbucket
// (recorded once, with the job's feed told of a merge), and the follow-up a
// failing check queues.
//
// THE JOB STAYS DONE. Only the pull request's state changes, and a merged or
// closed one marks when the job finished.
//
// GitHub's follow also closes an empty pull request and reads the failing
// check's log for its follow-up. This one does neither yet: a person sees
// those on Bitbucket.
func FollowOpened(ctx context.Context, src *Source, st *store.Store) error {
	if src == nil || st == nil {
		return nil
	}
	items, err := st.ListSaved()
	if err != nil || len(items) == 0 {
		return err
	}
	// A REPOSITORY THAT IS OFF HAS ITS PULL REQUESTS LEFT ALONE
	// ([factory.RepoSwitch]), as on GitHub.
	sw, err := st.RepoSwitch()
	if err != nil {
		return err
	}
	held := map[int]bool{}
	if desk, e := lease.Open(st, lease.Options{}); e == nil {
		if live, e := desk.Live(); e == nil {
			for _, l := range live {
				held[l.Job] = true
			}
		}
	}
	var rec *record.Record
	if opened, err := record.Open(st, record.Options{}); err == nil {
		rec = opened
	}
	for _, it := range items {
		if it.DoneHow == "closed_locally" || !factory.IsIssueJob(it) || it.PullRequest == nil || it.PullRequest.Number <= 0 || sw.OffJob(it) || !st.OnBitbucket(it) {
			continue
		}
		fresh, err := src.Follow(ctx, it)
		if err != nil {
			// The next pass reads it again; an unread pull request keeps
			// what it last said rather than guess.
			continue
		}
		followOne(ctx, st, rec, it, fresh, held[it.ID], src.now())
	}
	return nil
}

// followOne writes one pull request's fresh reading onto its job.
func followOne(ctx context.Context, st *store.Store, rec *record.Record, it factory.Item, fresh factory.PullRequest, held bool, now time.Time) {
	probe := it
	if it.FollowUp != nil {
		cp := *it.FollowUp
		probe.FollowUp = &cp
	}
	probe.PullRequest = &fresh
	// A pull request a run on another machine delivered is followed for its
	// state and checks, never repaired from here.
	initialWatch := probe.FollowUp == nil && probe.State == factory.StateShipped && probe.Publish == "pr" && probe.HeadCommit != "" && !factory.RunDeliveredPR(probe)
	pin := factory.PinDeliveredHead(&probe, fresh.HeadSHA)
	if initialWatch {
		factory.WatchPublishedPR(&probe)
	}
	ended := fresh.State == factory.PRMerged || fresh.State == factory.PRClosed
	followChanged := false
	if !held || ended {
		followChanged = factory.QueueCIFollowUp(&probe, now)
	}
	followChanged = followChanged || initialWatch || pin
	if reflect.DeepEqual(*it.PullRequest, fresh) && !followChanged {
		return
	}
	prev := it.PullRequest.State
	applied := false
	write := st.Annotate
	if followChanged {
		write = st.Update
	}
	if err := write(it.ID, func(item *factory.Item) error {
		if item.PullRequest == nil {
			return nil
		}
		// A publish, a ready transition or a public act may have finished
		// while this read was in flight: never restore the older reading
		// over that newer local receipt. The next read carries it.
		if item.PullRequest.HeadSHA != it.PullRequest.HeadSHA || item.PullRequest.Draft != it.PullRequest.Draft || item.PullRequest.State != it.PullRequest.State ||
			item.PullRequest.BaseBranch != it.PullRequest.BaseBranch || item.PullRequest.Title != it.PullRequest.Title || item.PullRequest.Body != it.PullRequest.Body {
			return nil
		}
		cp := fresh
		if cp.ChecksRead && item.Stream != nil && (item.PullRequest.Checks != cp.Checks || !item.PullRequest.ChecksRead) {
			words := []string{}
			for _, check := range cp.CheckRuns {
				words = append(words, check.Name+": "+check.State)
			}
			item.Stream.Log = append(item.Stream.Log, factory.LogLine{At: now, Tone: "said", Text: "Bitbucket checks · " + strings.Join(words, " · ")})
		}
		if item.PullRequest.Draft && !cp.Draft && cp.State == factory.PROpen && item.Stream != nil {
			words := fmt.Sprintf("PR #%d observed ready for review on Bitbucket · head %s", cp.Number, cp.HeadSHA)
			if !item.Publishing {
				item.Note(now, words)
			}
			item.Stream.Log = append(item.Stream.Log, factory.LogLine{At: now, Tone: "ok", Text: words})
		}
		item.PullRequest = &cp
		factory.PinDeliveredHead(item, cp.HeadSHA)
		if initialWatch && item.FollowUp == nil {
			factory.WatchPublishedPR(item)
		}
		if !held || ended {
			factory.QueueCIFollowUp(item, now)
		}
		item.DismissedBy = nil
		if ended && item.DoneAt.IsZero() {
			item.DoneAt = now.UTC()
		}
		applied = true
		return nil
	}); err != nil || !applied {
		return
	}
	kind := ""
	switch {
	case fresh.State == factory.PRMerged && prev != factory.PRMerged:
		kind = record.PRMerged
	case fresh.State == factory.PRClosed && prev != factory.PRClosed:
		kind = record.PRClosed
	}
	if kind == "" {
		return
	}
	handle := ""
	if kind == record.PRMerged {
		handle = fresh.MergedBy
		// A MERGE A PERSON MADE ON BITBUCKET is seen here and nowhere else,
		// so the job's feed (Jira) is told of it here.
		if it.SourceRef != "" {
			inbox.Notify(ctx, st, it.ID, inbox.Merged(fresh.URL))
		}
	}
	if rec != nil {
		_, _ = rec.Append(ctx, record.Event{Kind: kind, Job: it.ID, Handle: handle, Detail: "pr · " + fresh.URL})
	}
}
