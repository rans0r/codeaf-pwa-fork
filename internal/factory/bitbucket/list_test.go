package bitbucket_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Agent-Field/codeaf/internal/factory/bitbucket"
)

// THE REPOSITORIES A PERSON CAN PICK are listed workspace by workspace:
// Bitbucket removed the one call across every workspace (CHANGE-2770, 14 April
// 2026), so the workspaces come first and each is listed on its own, every
// page of it.
func TestRepositoriesAreListedWorkspaceByWorkspace(t *testing.T) {
	f := newFake(t)
	f.on(http.MethodGet, "/2.0/user/workspaces", func(w http.ResponseWriter, r *http.Request) {
		reply(w, http.StatusOK, map[string]any{"values": []any{
			map[string]any{"workspace": map[string]any{"slug": "acme"}},
			map[string]any{"workspace": map[string]any{"slug": "solo"}},
		}})
	})
	f.on(http.MethodGet, "/2.0/repositories/acme", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			reply(w, http.StatusOK, map[string]any{"values": []any{
				map[string]any{"full_name": "acme/api", "is_private": false, "size": 2048, "language": "go", "has_issues": true, "updated_on": "2026-12-01T10:00:00+00:00"},
			}})
			return
		}
		reply(w, http.StatusOK, map[string]any{
			"values": []any{map[string]any{"full_name": "acme/widgets", "is_private": true, "size": 5 << 20}},
			"next":   f.srv.URL + "/2.0/repositories/acme?page=2",
		})
	})
	f.json(http.MethodGet, "/2.0/repositories/solo", http.StatusOK, map[string]any{"values": []any{}})

	repos, err := f.client().Repositories(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range repos {
		names = append(names, r.FullName)
	}
	if strings.Join(names, ",") != "acme/widgets,acme/api" {
		t.Fatalf("listed %v, want acme/widgets then acme/api", names)
	}
	if !repos[0].Private || repos[0].SizeBytes != 5<<20 || repos[1].Language != "go" || !repos[1].HasIssues || repos[1].UpdatedOn.IsZero() {
		t.Fatalf("repositories read as %+v", repos)
	}
}

// A WORKSPACE LIST BITBUCKET REFUSES says which scope was missing, because the
// person's next move is a new token, and "403" alone does not say so.
func TestARefusedWorkspaceListNamesTheScope(t *testing.T) {
	f := newFake(t)
	f.json(http.MethodGet, "/2.0/user/workspaces", http.StatusForbidden, map[string]any{"error": map[string]any{"message": "Your credentials lack one or more required privilege scopes."}})
	_, err := f.client().Repositories(context.Background())
	var refused *bitbucket.APIError
	if !errors.As(err, &refused) || refused.StatusCode != http.StatusForbidden {
		t.Fatalf("err = %v, want Bitbucket's 403", err)
	}
	if strings.Count(err.Error(), "read:workspace:bitbucket") != 2 {
		t.Fatalf("err = %q, want it to name read:workspace:bitbucket as the gap and among the scopes to tick", err)
	}
}

// ONE WORKSPACE THAT CANNOT BE LISTED HIDES ONLY ITSELF. A workspace behind an
// IP allowlist, or one the person lacks rights in, answers 403; the others'
// repositories are still the person's to pick. Only when no workspace could be
// listed is the listing an error.
func TestAWorkspaceThatCannotBeListedHidesOnlyItself(t *testing.T) {
	f := newFake(t)
	f.json(http.MethodGet, "/2.0/user/workspaces", http.StatusOK, map[string]any{"values": []any{
		map[string]any{"workspace": map[string]any{"slug": "acme"}},
		map[string]any{"workspace": map[string]any{"slug": "corp"}},
	}})
	f.json(http.MethodGet, "/2.0/repositories/acme", http.StatusOK, map[string]any{"values": []any{map[string]any{"full_name": "acme/api"}}})
	f.json(http.MethodGet, "/2.0/repositories/corp", http.StatusForbidden, map[string]any{"type": "error", "error": map[string]any{"message": "IP not allowed"}})
	repos, err := f.client().Repositories(context.Background())
	if err != nil || len(repos) != 1 || repos[0].FullName != "acme/api" {
		t.Fatalf("listing = %+v, %v; want acme/api despite corp's refusal", repos, err)
	}

	f = newFake(t)
	f.json(http.MethodGet, "/2.0/user/workspaces", http.StatusOK, map[string]any{"values": []any{map[string]any{"workspace": map[string]any{"slug": "corp"}}}})
	f.json(http.MethodGet, "/2.0/repositories/corp", http.StatusForbidden, map[string]any{"type": "error", "error": map[string]any{"message": "IP not allowed"}})
	if _, err := f.client().Repositories(context.Background()); err == nil || !strings.Contains(err.Error(), "IP not allowed") {
		t.Fatalf("err = %v, want corp's refusal when no workspace could be listed", err)
	}
}
