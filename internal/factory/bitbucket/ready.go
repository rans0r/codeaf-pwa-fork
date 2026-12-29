package bitbucket

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/Agent-Field/codeaf/internal/factory"
)

// readyAttempts is how many times an automatic job's ready-for-review is
// tried through transient failures, as on GitHub.
const readyAttempts = 3

// Ready marks the job's draft pull request ready for review, through the
// recorded publication door only. It never pushes, replaces the description
// or merges.
func (s *Source) Ready(ctx context.Context, it factory.Item) (factory.PullRequest, error) {
	return s.ReadyChecked(ctx, it, nil)
}

// ReadyChecked is [Source.Ready] with before called immediately before the
// write on every attempt, so execution authority is rechecked after the
// preparatory reads.
func (s *Source) ReadyChecked(ctx context.Context, it factory.Item, before func(context.Context) error) (factory.PullRequest, error) {
	if err := factory.CheckPersonStop(it); err != nil {
		return factory.PullRequest{}, err
	}
	var pr factory.PullRequest
	var err error
	for attempt := 0; attempt < readyAttempts; attempt++ {
		// Each attempt starts with a complete live read, so an uncertain
		// earlier success is observed rather than replayed.
		pr, err = s.readyOnce(ctx, it, before)
		if err == nil || !factory.Automatic(it) || !transient(err) || attempt+1 == readyAttempts || ctx.Err() != nil {
			return pr, err
		}
		if err = s.wait(ctx, time.Duration(1<<attempt)*time.Second); err != nil {
			return pr, err
		}
	}
	return pr, err
}

func (s *Source) wait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func transient(err error) bool {
	var api *APIError
	if errors.As(err, &api) {
		return api.StatusCode == 429 || api.StatusCode >= 500 && api.StatusCode <= 599
	}
	var network net.Error
	return errors.As(err, &network) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)
}

// readyOnce is one attempt. Bitbucket's update takes no expected head, so the
// pull request is read again right before the write and refused if its head
// moved; a push in the moment between that read and the write is caught by
// the confirming read after it, which refuses to report success.
func (s *Source) readyOnce(ctx context.Context, it factory.Item, before func(context.Context) error) (factory.PullRequest, error) {
	if !factory.ReadinessPending(it) {
		return factory.PullRequest{}, fmt.Errorf("a final reviewed snapshot is required before marking ready")
	}
	fresh, err := s.Follow(ctx, it)
	if err != nil {
		return fresh, err
	}
	if fresh.HeadSHA != it.FollowUp.Readiness.Head {
		return fresh, fmt.Errorf("PR head moved; a fresh final review is required")
	}
	if fresh.State != factory.PROpen {
		return fresh, fmt.Errorf("PR is no longer open")
	}
	// A pull request someone already marked ready is the outcome wanted.
	if !fresh.Draft {
		return fresh, nil
	}
	check := it
	check.PullRequest = &fresh
	if err := factory.ReadinessGate(check); err != nil {
		return fresh, err
	}
	if fresh.ReadinessKey == "" || fresh.ReadinessKey != it.FollowUp.Readiness.Key {
		return fresh, fmt.Errorf("PR description, diff, checks or feedback changed; a fresh final review is required")
	}
	ws, slug, err := s.repoOf(ctx, it)
	if err != nil {
		return fresh, err
	}
	if !s.watching(ws + "/" + slug) {
		return fresh, factory.ErrReadOnly
	}
	current, err := s.api.PullRequest(ctx, ws, slug, fresh.Number)
	if err != nil {
		return fresh, err
	}
	if current.SourceCommit != fresh.HeadSHA || !current.Draft {
		return fresh, fmt.Errorf("PR changed while preparing to mark it ready; check its current state before retrying")
	}
	if before != nil {
		if err := before(ctx); err != nil {
			return fresh, err
		}
	}
	ready := false
	if _, err := s.api.UpdatePullRequest(ctx, ws, slug, fresh.Number, PullUpdate{Title: current.Title, Description: current.Description, Reviewers: current.Reviewers, Draft: &ready}); err != nil {
		return fresh, err
	}
	after, err := s.Follow(ctx, it)
	if err != nil {
		return fresh, fmt.Errorf("ready-for-review outcome needs confirmation: %w", err)
	}
	if after.State != factory.PROpen || after.Draft || after.HeadSHA != fresh.HeadSHA {
		return after, fmt.Errorf("PR changed while marking ready; check its current state before retrying")
	}
	return after, nil
}
