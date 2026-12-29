package bitbucket

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Agent-Field/codeaf/internal/factory"
)

func TestLinkSourceNamesTheNewPullRequestPageAndWritesNothing(t *testing.T) {
	s := NewLinkSource("acme/widget")
	if got, want := s.PullRequestLink(factory.Item{}, "factory/12-fix it"), "https://bitbucket.org/acme/widget/pull-requests/new?source=factory%2F12-fix+it&t=1"; got != want {
		t.Fatalf("link = %q, want %q", got, want)
	}
	if got := s.PullRequestLink(factory.Item{}, " "); got != "" {
		t.Fatalf("a link with no branch = %q", got)
	}
	if _, err := s.Write(context.Background(), factory.Action{Verb: "pr"}); !errors.Is(err, factory.ErrReadOnly) {
		t.Fatalf("Write = %v, want ErrReadOnly", err)
	}
}

// A client over a connection's own signed transport adds no credential: the
// connection's is the one Bitbucket reads.
func TestOverSendsWhatTheSignedClientSigns(t *testing.T) {
	var auth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"nickname":"sam"}`))
	}))
	defer server.Close()
	signed := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.SetBasicAuth("me@example.com", "ATATT-token")
		return http.DefaultTransport.RoundTrip(r)
	})}
	c := Over(signed)
	c.Base = server.URL
	user, err := c.Me(context.Background())
	if err != nil || user.Nickname != "sam" {
		t.Fatalf("Me = %+v, %v", user, err)
	}
	if want := "Basic bWVAZXhhbXBsZS5jb206QVRBVFQtdG9rZW4="; auth != want {
		t.Fatalf("Authorization = %q, want %q", auth, want)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
