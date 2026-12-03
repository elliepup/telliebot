package logging

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/url"
	"strings"
	"testing"
)

const token = "aW50ZXJhY3Rpb246MTIzNDU2Nzg5MDpBQkNkZWYtXzEyMw.x-Y_z"

func TestRedact(t *testing.T) {
	cases := map[string]string{
		"https://discord.com/api/v9/interactions/1234/" + token + "/callback":       "https://discord.com/api/v9/interactions/1234/[token]/callback",
		"https://discord.com/api/v9/webhooks/5678/" + token + "/messages/@original": "https://discord.com/api/v9/webhooks/5678/[token]/messages/@original",
		"https://discord.com/api/v9/channels/42/messages":                           "https://discord.com/api/v9/channels/42/messages",
		"no url here": "no url here",
	}
	for in, want := range cases {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoggerRedactsErrors(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf)
	// What discordgo returns when the network fails mid-request.
	err := &url.Error{Op: "Post", URL: "https://discord.com/api/v9/interactions/1234/" + token + "/callback", Err: errors.New("i/o timeout")}
	l.Error("respond", "err", err, "wrapped", fmt.Errorf("edit: %w", err), "url", err.URL, "count", 3)
	l.Info("bad " + err.URL)

	out := buf.String()
	if strings.Contains(out, token) {
		t.Fatalf("token leaked:\n%s", out)
	}
	for _, want := range []string{"interactions/1234/[token]/callback", "i/o timeout", "count=3", `msg="bad https://`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

// slog.SetDefault sends the standard log package (which discordgo logs
// through) to the handler too, so those lines are redacted as well.
func TestStandardLogIsRedacted(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	defer slog.SetDefault(prev)
	slog.SetDefault(New(&buf))
	log.Printf("discordgo: request failed: https://discord.com/api/v9/webhooks/5678/%s/messages/@original", token)
	if out := buf.String(); strings.Contains(out, token) || !strings.Contains(out, "[token]") {
		t.Errorf("got %q", out)
	}
}
