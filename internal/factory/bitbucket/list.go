package bitbucket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// RepositoryInfo is one repository a person can pick for the factory.
type RepositoryInfo struct {
	FullName  string
	Private   bool
	SizeBytes int64
	Language  string
	HasIssues bool
	UpdatedOn time.Time
}

// workspaceScope is what a token needs to name its workspaces. Bitbucket does
// not document it for this call, so a refusal names it as the likely gap
// rather than leaving a bare status.
const workspaceScope = "read:workspace:bitbucket"

// Repositories lists every repository the token can read, workspace by
// workspace.
//
// THERE IS NO ONE CALL ACROSS WORKSPACES. Bitbucket removed those
// (`/repositories?role=member`, `/workspaces`, CHANGE-2770, 14 April 2026), so
// the person's workspaces come first (`/user/workspaces`) and each is listed
// on its own.
func (c *Client) Repositories(ctx context.Context) ([]RepositoryInfo, error) {
	var workspaces []string
	err := c.pages(ctx, "/user/workspaces?pagelen=100", func(raw json.RawMessage) error {
		var access struct {
			Workspace struct {
				Slug string `json:"slug"`
			} `json:"workspace"`
		}
		if err := json.Unmarshal(raw, &access); err != nil {
			return err
		}
		if access.Workspace.Slug != "" {
			workspaces = append(workspaces, access.Workspace.Slug)
		}
		return nil
	})
	var refused *APIError
	if errors.As(err, &refused) && (refused.StatusCode == http.StatusForbidden || refused.StatusCode == http.StatusUnauthorized) {
		refused.Detail = fmt.Sprintf("the API token may need the %s scope to list your workspaces", workspaceScope)
		return nil, refused
	}
	if err != nil {
		return nil, err
	}
	// ONE WORKSPACE THAT CANNOT BE LISTED HIDES ONLY ITSELF (an IP allowlist,
	// no rights in it): the others are still the person's to pick, and the
	// listing fails only when no workspace could be read.
	var out []RepositoryInfo
	var firstErr error
	listed := 0
	for _, workspace := range workspaces {
		err := c.pages(ctx, "/repositories/"+url.PathEscape(workspace)+"?pagelen=100", func(raw json.RawMessage) error {
			var r struct {
				FullName  string    `json:"full_name"`
				Private   bool      `json:"is_private"`
				Size      int64     `json:"size"`
				Language  string    `json:"language"`
				HasIssues bool      `json:"has_issues"`
				UpdatedOn time.Time `json:"updated_on"`
			}
			if err := json.Unmarshal(raw, &r); err != nil {
				return err
			}
			out = append(out, RepositoryInfo{FullName: r.FullName, Private: r.Private, SizeBytes: r.Size, Language: r.Language, HasIssues: r.HasIssues, UpdatedOn: r.UpdatedOn})
			return nil
		})
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		listed++
	}
	if listed == 0 && firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}
