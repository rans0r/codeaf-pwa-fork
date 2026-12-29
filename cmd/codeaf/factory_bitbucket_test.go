package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func bitbucketStdin(t *testing.T, token string) {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = writer.WriteString(token + "\n")
	_ = writer.Close()
	oldInput, oldTTY := connectInput, connectInputIsTTY
	connectInput, connectInputIsTTY = reader, func(*os.File) bool { return false }
	t.Cleanup(func() { connectInput, connectInputIsTTY = oldInput, oldTTY; _ = reader.Close() })
}

func stubBitbucketConnect(t *testing.T, fn func(context.Context, string, string, string) (string, error)) {
	t.Helper()
	old := factoryBitbucketConnect
	factoryBitbucketConnect = fn
	t.Cleanup(func() { factoryBitbucketConnect = old })
}

func TestFactoryBitbucketConnectKeepsWhatBitbucketAccepts(t *testing.T) {
	dir := t.TempDir()
	bitbucketStdin(t, "ATATT-test-token")
	stubBitbucketConnect(t, func(_ context.Context, profile, email, token string) (string, error) {
		if profile != dir || email != "me@example.com" || token != "ATATT-test-token" {
			t.Fatalf("connected %q %q %q", profile, email, token)
		}
		return "sam", nil
	})
	output, restore := captureConnect(t)
	defer restore()
	if err := runFactoryBitbucket(context.Background(), dir, []string{"connect", "--email", "me@example.com"}); err != nil {
		t.Fatal(err)
	}
	if want := "bitbucket is connected · sam · factory pull requests on bitbucket.org open as this account\n"; output.String() != want {
		t.Fatalf("output = %q, want %q", output.String(), want)
	}
}

// Status and disconnect read and clear the one Bitbucket connector, the row
// Settings › Connectors shows.
func TestFactoryBitbucketStatusAndDisconnectReadTheConnector(t *testing.T) {
	dir := t.TempDir()
	output, restore := captureConnect(t)
	defer restore()
	if err := runFactoryBitbucket(context.Background(), dir, []string{"status"}); err != nil || !strings.HasPrefix(output.String(), "bitbucket · not connected") {
		t.Fatalf("status = %q, %v", output.String(), err)
	}
	output.Reset()
	if err := runFactoryBitbucket(context.Background(), dir, []string{"disconnect"}); err != nil || output.String() != "bitbucket is disconnected\n" {
		t.Fatalf("disconnect = %q, %v", output.String(), err)
	}
}

func TestFactoryBitbucketConnectSaysBitbucketsRefusalWithoutTheToken(t *testing.T) {
	bitbucketStdin(t, "ATATT-bad-token")
	stubBitbucketConnect(t, func(context.Context, string, string, string) (string, error) {
		return "", errors.New("Bitbucket did not accept that key: 401 Unauthorized ATATT-bad-token")
	})
	_, restore := captureConnect(t)
	defer restore()
	err := runFactoryBitbucket(context.Background(), t.TempDir(), []string{"connect", "--email", "me@example.com"})
	if err == nil || !strings.HasPrefix(err.Error(), "bitbucket did not connect · ") || strings.Contains(err.Error(), "ATATT-bad-token") {
		t.Fatalf("err = %v, want a refusal that does not repeat the token", err)
	}
}

func TestFactoryBitbucketConnectTakesTheTokenAlone(t *testing.T) {
	bitbucketStdin(t, "ATATT-test-token")
	stubBitbucketConnect(t, func(_ context.Context, _, email, token string) (string, error) {
		if email != "" || token != "ATATT-test-token" {
			t.Fatalf("connected %q %q", email, token)
		}
		return "", nil
	})
	output, restore := captureConnect(t)
	defer restore()
	if err := runFactoryBitbucket(context.Background(), t.TempDir(), []string{"connect"}); err != nil {
		t.Fatal(err)
	}
	if want := "bitbucket is connected · your API token · factory pull requests on bitbucket.org open as this account\n"; output.String() != want {
		t.Fatalf("output = %q, want %q", output.String(), want)
	}
}
