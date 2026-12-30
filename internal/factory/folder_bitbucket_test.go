package factory

import "testing"

func TestBitbucketRemoteNameReadsEveryCloudShape(t *testing.T) {
	for remote, want := range map[string]string{
		"https://bitbucket.org/Acme/Widget.git":         "acme/widget",
		"https://someone@bitbucket.org/acme/widget.git": "acme/widget",
		"https://bitbucket.org/acme/widget":             "acme/widget",
		"git@bitbucket.org:acme/widget.git":             "acme/widget",
		"ssh://git@bitbucket.org/acme/widget.git":       "acme/widget",
		"git@ssh.bitbucket.org:acme/widget.git":         "acme/widget",
		"ssh://git@ssh.bitbucket.org/acme/widget.git":   "acme/widget",
		"https://ssh.bitbucket.org/acme/widget.git":     "",
		"https://github.com/acme/widget.git":            "",
		"https://bitbucket.example.com/scm/acme/w.git":  "",
		"https://bitbucket.org/acme/widget/extra.git":   "",
		"": "",
	} {
		if got := BitbucketRemoteName(remote); got != want {
			t.Errorf("BitbucketRemoteName(%q) = %q, want %q", remote, got, want)
		}
	}
}
