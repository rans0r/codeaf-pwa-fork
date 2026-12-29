package connect

import (
	"fmt"
	"net/http"
	"strings"
)

// Bitbucket Cloud: a key service written by hand, beside GitHub.
//
// The catalog (catalog.go) knows Bitbucket, but only as a trip through a
// browser, which needs an application somebody registered with Atlassian
// first, so the catalog leaves it out. Bitbucket takes a personal API token
// with Bitbucket scopes in the older name-and-password shape, with the
// Atlassian account's email (https://support.atlassian.com/bitbucket-cloud/
// docs/using-api-tokens/, read 2026-12-29). That is a key a person can paste,
// so it is this one entry and the machinery every key service already shares.
//
// A personal API token needs the email; a workspace or repository access
// token rides alone, as a bearer token ([keyPlug.refusal] says which was
// missing when Bitbucket refuses a token alone).
//
// THE FACTORY READS THIS CONNECTION. A job on a folder whose origin is on
// bitbucket.org opens its pull request with the client this connection signs
// ([Manager.Client]), so connecting it here, in the terminal or in Settings ›
// Connectors, is connecting it for the Factory too. Pushing never uses it: a
// push is the person's own git.

// BitbucketID is Bitbucket's id on the registry and in the store file.
const BitbucketID = "bitbucket"

// bitbucketAPI is Bitbucket Cloud's REST root.
const bitbucketAPI = "https://api.bitbucket.org/2.0"

// BitbucketTokenLink is where a person makes the API token.
const BitbucketTokenLink = "https://id.atlassian.com/manage-profile/security/api-tokens"

// bitbucketPlug is the hand-written entry.
//
// ITS CHECK ASKS WHO THE TOKEN IS, and only a 401 refuses it. The account
// read needs a user scope a person is not told to tick, and Bitbucket answers
// a token it knows without that scope with 403, which is still a good token.
// A read across workspaces (`/repositories?role=member`) is no check at all:
// Bitbucket removed those on 14 April 2026 (CHANGE-2770).
func bitbucketPlug() *keyPlug {
	return &keyPlug{
		service: Service{
			ID:       BitbucketID,
			Name:     "Bitbucket",
			Category: categoryDeveloper,
			Blurb:    "Bitbucket Cloud's own API — your repositories and pull requests — and the Factory's pull requests on bitbucket.org.",
			KeyAsk:   "Your Atlassian email and an API token with Bitbucket scopes, written email:token",
			KeyHint:  BitbucketTokenLink,
			Auth:     AuthKey,
			Address:  bitbucketAPI,
		},
		base:  bitbucketAPI,
		blank: blank{label: "Atlassian email"},
		carry: carry{kind: carryBearerOrBasic},
		probe: probe{address: bitbucketAPI + "/user", accepts: []int{http.StatusOK, http.StatusForbidden}},
	}
}

func init() {
	Register(bitbucketPlug())
	RegisterGenericCapabilities(BitbucketID, map[string]string{serviceRequestTool(BitbucketID): CapabilityAct})
}

// refusal is the answer to a key the check refused, when the service's own
// words would not tell a person what to do; empty keeps the service's words.
//
// A TOKEN ALONE IS SHORT OF ITS EMAIL. Bitbucket takes a workspace or
// repository access token alone, as a bearer token, but refuses a personal
// Atlassian API token sent that way ("Token is invalid, expired, or not
// supported for this endpoint"), although the token is good and Atlassian
// records it as used. The desktop's box shows no instruction, so the refusal
// is where the person learns to add their email.
func (p *keyPlug) refusal(key string, err error) string {
	if p.carry.kind != carryBearerOrBasic || strings.Contains(key, ":") || !strings.Contains(err.Error(), "401") {
		return ""
	}
	return p.service.Name + " did not accept the token without your " + p.blank.label + " · add the email and try again"
}

// pairOrToken reads a key for the pair-or-bearer carry: a name and a key
// from two boxes (the desktop sends its ask's answer, a space, then the key),
// a pasted name:key, or an access token alone.
//
// THE NAME HAS A BOX OF ITS OWN so nobody types the colon: a blank with a
// label and no name is asked beside the key (plugins.list's ask) and is part
// of the key, not of the address.
func (p *keyPlug) pairOrToken(parts []string) (string, string, error) {
	switch len(parts) {
	case 1:
		return "", parts[0], nil
	case 2:
		return "", parts[0] + ":" + parts[1], nil
	}
	return "", "", fmt.Errorf("%s needs your %s and the token, with no spaces in either", p.service.Name, p.blank.label)
}
