package connect

import (
	"errors"
	"net/http"
	"testing"
)

type seenRequest struct{ got *http.Request }

func (s *seenRequest) RoundTrip(r *http.Request) (*http.Response, error) {
	s.got = r
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: r}, nil
}

// BITBUCKET IS CONNECTED WITH A KEY BESIDE GITHUB: the catalog offers it only
// through a browser trip nobody registered, so a hand-written plug takes the
// Atlassian email and an API token, written email:token, and signs every call
// with them as Bitbucket's REST API asks.
func TestBitbucketIsConnectedWithAnEmailAndAPIToken(t *testing.T) {
	var plug Plug
	for _, p := range Registered() {
		if p.Service().ID == BitbucketID {
			plug = p
		}
	}
	if plug == nil {
		t.Fatal("bitbucket is not offered")
	}
	service := plug.Service()
	if service.Auth != AuthKey || service.Name != "Bitbucket" || service.KeyAsk == "" || service.KeyHint == "" {
		t.Fatalf("service = %+v", service)
	}
	key, ok := plug.(*keyPlug)
	if !ok {
		t.Fatalf("plug = %T, want a key plug", plug)
	}
	// The check asks who the token is. A token without the user scope is
	// still a token Bitbucket knows (403); only a 401 refuses it.
	if key.probe.address != "https://api.bitbucket.org/2.0/user" {
		t.Fatalf("probe = %q", key.probe.address)
	}
	for status, want := range map[int]bool{http.StatusOK: true, http.StatusForbidden: true, http.StatusUnauthorized: false} {
		if got := accepted(key.probe.accepts, status); got != want {
			t.Errorf("HTTP %d accepted = %v, want %v", status, got, want)
		}
	}
	for _, c := range []struct{ pasted, want string }{
		// The token alone: the desktop's box asks for a key and nothing more,
		// and Bitbucket takes an API token as a bearer token with no email.
		{"ATATT-token", "Bearer ATATT-token"},
		// The email and the token: basic auth, as Bitbucket's own examples.
		{"me@example.com:ATATT-token", "Basic bWVAZXhhbXBsZS5jb206QVRBVFQtdG9rZW4="},
	} {
		_, token, err := key.read(c.pasted)
		if err != nil {
			t.Fatal(err)
		}
		seen := &seenRequest{}
		request, _ := http.NewRequest(http.MethodGet, "https://api.bitbucket.org/2.0/user", nil)
		if _, err := key.sign(seen, token).RoundTrip(request); err != nil {
			t.Fatal(err)
		}
		if got := seen.got.Header.Get("Authorization"); got != c.want {
			t.Fatalf("%q signed as %q, want %q", c.pasted, got, c.want)
		}
	}
}

// A TOKEN ALONE THAT BITBUCKET REFUSES IS ANSWERED WITH THE FIX. A personal
// Atlassian API token is refused as a bearer token ("Token is invalid,
// expired, or not supported for this endpoint") and the desktop's box shows
// no instruction, so the refusal itself says to add the email.
func TestABitbucketTokenRefusedAloneSaysToAddTheEmail(t *testing.T) {
	key := bitbucketPlug()
	unauthorized := errors.New("401 Unauthorized: Token is invalid, expired, or not supported for this endpoint.")
	want := "Bitbucket did not accept the token without your Atlassian email · add the email and try again"
	if got := key.refusal("ATATT-token", unauthorized); got != want {
		t.Fatalf("token alone refused as %q, want %q", got, want)
	}
	if len([]rune(want)) > 120 {
		t.Fatalf("the refusal is %d characters, past the 120 a refusal keeps", len([]rune(want)))
	}
	// With the email it was a real refusal, and Bitbucket's own words stand.
	if got := key.refusal("me@example.com:ATATT-token", unauthorized); got != "" {
		t.Fatalf("email:token refused as %q, want Bitbucket's words", got)
	}
	// Only Bitbucket's pair-or-bearer carry knows a token alone is short.
	if got := (&keyPlug{service: Service{Name: "Other"}}).refusal("abc", unauthorized); got != "" {
		t.Fatalf("another service refused as %q", got)
	}
}

// THE EMAIL HAS ITS OWN BOX. A key service whose blank has a label and no
// name asks for it beside the key (plugins.list's ask), the desktop sends it
// as the answer, and the two become the email:token pair, so nobody has to
// type the colon. A pasted email:token, and an access token alone, still do.
func TestBitbucketAsksForTheEmailInItsOwnBox(t *testing.T) {
	m, err := NewManager(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var ask *PluginAsk
	for _, p := range m.Plugins() {
		if p.ID == BitbucketID {
			ask = p.Ask
		}
	}
	if ask == nil || ask.Label != "Atlassian email" {
		t.Fatalf("bitbucket ask = %+v, want a box labelled Atlassian email", ask)
	}
	key := bitbucketPlug()
	for _, c := range []struct{ answer, want string }{
		{"me@example.com ATATT-token", "me@example.com:ATATT-token"},
		{"me@example.com:ATATT-token", "me@example.com:ATATT-token"},
		{"ATATT-token", "ATATT-token"},
	} {
		blank, got, err := key.read(c.answer)
		if err != nil || blank != "" || got != c.want {
			t.Errorf("read(%q) = %q %q %v, want key %q", c.answer, blank, got, err, c.want)
		}
	}
	if _, _, err := key.read("me@example.com ATATT token"); err == nil {
		t.Error("a token with a space in it was read")
	}
}
