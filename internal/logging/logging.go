// Package logging sets up the bot's logger.
package logging

import (
	"io"
	"log/slog"
	"regexp"
)

// tokenInURL matches the token in a Discord interaction or webhook URL:
// /interactions/<id>/<token>/... and /webhooks/<app id>/<token>/...
// discordgo puts interaction tokens there, and a network error (a timeout,
// a reset connection) includes the whole URL. A token can answer or edit
// that interaction for 15 minutes, so it mustn't reach the logs.
var tokenInURL = regexp.MustCompile(`(/(?:interactions|webhooks)/\d+/)[A-Za-z0-9_.\-]+`)

// Redact hides Discord interaction tokens in s.
func Redact(s string) string {
	return tokenInURL.ReplaceAllString(s, "${1}[token]")
}

// New returns a text logger writing to w that redacts tokens from the
// message and from every string and error value.
func New(w io.Writer) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{ReplaceAttr: replaceAttr}))
}

func replaceAttr(_ []string, a slog.Attr) slog.Attr {
	if a.Value.Kind() == slog.KindString {
		if s := a.Value.String(); tokenInURL.MatchString(s) {
			return slog.String(a.Key, Redact(s))
		}
		return a
	}
	if a.Value.Kind() != slog.KindAny {
		return a
	}
	if err, ok := a.Value.Any().(error); ok && err != nil {
		if s := err.Error(); tokenInURL.MatchString(s) {
			return slog.String(a.Key, Redact(s))
		}
	}
	return a
}
