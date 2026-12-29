package serve

import (
	"strings"
	"testing"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/api"
	"github.com/Agent-Field/codeaf/internal/factory/route"
)

// A RULE SENDS WORK TO A FOLDER ONLY IN PERSONAL. An organization's server
// cannot reach a person's laptop, and its create door already refuses a
// folder; a rule naming one would let intake make the job anyway.
func TestAnOrganizationsRuleMayNotSendWorkToAFolder(t *testing.T) {
	f := peopleV2Setup(t, api.FactoryTeam)
	table := []route.Rule{{Name: "fl", When: route.Match{Sources: []string{"jira"}}, Then: route.Action{Repo: "/srv/checkout", Start: route.StartAuto}}}
	w := identityRequest(f.h, "PUT", "/v1/routes", rulesBody(t, map[string]any{"rules": table}), "operator-secret", nil)
	if w.Code != 422 || !strings.Contains(w.Body.String(), "only be used in Personal") {
		t.Fatalf("folder rule on an organization = %d %s, want %q", w.Code, w.Body, factory.FolderOnlyPersonalWords)
	}
	if saved, _ := f.st.Routes(); len(saved) != 0 {
		t.Fatalf("a refused folder rule was saved: %#v", saved)
	}
}
