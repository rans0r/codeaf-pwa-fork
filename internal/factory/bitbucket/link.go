package bitbucket

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/Agent-Field/codeaf/internal/factory"
)

// LinkSource is a Bitbucket repository on a computer with no Bitbucket API
// connection. It writes nothing: the job's branch is pushed with the person's
// own git, and the pull request is theirs to open from the link this source
// gives ([run.PullRequestLinker]), the same page Bitbucket prints after a push.
type LinkSource struct {
	repo string
}

// NewLinkSource is the link-only source of repo, `workspace/slug`.
func NewLinkSource(repo string) *LinkSource { return &LinkSource{repo: strings.TrimSpace(repo)} }

// Name is "bitbucket".
func (s *LinkSource) Name() string { return sourceName }

// Read reads nothing, as [Source.Read] does not.
func (s *LinkSource) Read(_ context.Context, since string) ([]factory.Item, string, error) {
	return nil, since, nil
}

// Write refuses every verb: with no API connection there is nothing to write
// with, and the refusal says how to get one.
func (s *LinkSource) Write(context.Context, factory.Action) (factory.Receipt, error) {
	return factory.Receipt{}, fmt.Errorf("bitbucket is not connected on this computer, so codeaf cannot write to %s; run codeaf factory bitbucket connect: %w", s.repo, factory.ErrReadOnly)
}

// PullRequestLink is Bitbucket's page for opening a pull request from branch.
func (s *LinkSource) PullRequestLink(_ factory.Item, branch string) string {
	if s.repo == "" || strings.TrimSpace(branch) == "" {
		return ""
	}
	return "https://bitbucket.org/" + s.repo + "/pull-requests/new?source=" + url.QueryEscape(branch) + "&t=1"
}
