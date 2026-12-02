package pick

import (
	"context"
	"fmt"
	"time"
)

// Episode is one upcoming episode of a followed title.
type Episode struct {
	// Season is 0 when the source doesn't number seasons (AniList counts
	// episodes per entry, and each season is its own entry), and
	// SpecialsSeason for specials.
	Season int
	Number int
	Name   string // empty when unknown
	// AirsAt is the exact air time, or midnight UTC of the air date when
	// DateOnly is set.
	AirsAt   time.Time
	DateOnly bool
}

// SpecialsSeason is the Season of a special, which TMDB files under
// season 0.
const SpecialsSeason = -1

// Label is a short episode label: "S2E5", "Episode 7", or "Special 3".
func (e Episode) Label() string {
	if e.Season == SpecialsSeason {
		return fmt.Sprintf("Special %d", e.Number)
	}
	if e.Season > 0 {
		return fmt.Sprintf("S%dE%d", e.Season, e.Number)
	}
	return fmt.Sprintf("Episode %d", e.Number)
}

// Airing is what a source knows about a title's upcoming episodes.
type Airing struct {
	// Upcoming lists known episodes that haven't aired yet, soonest first.
	// TMDB only ever knows the next one.
	Upcoming []Episode
	// Ended is true when the title has finished or been cancelled, so
	// nothing more will air.
	Ended bool
}

// AiringSource is a Source that can look up a title's upcoming episodes,
// given its Result ID.
type AiringSource interface {
	Airing(ctx context.Context, id string) (Airing, error)
}
