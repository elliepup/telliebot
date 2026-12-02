package bot

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/mood"
	"github.com/elliepup/telliebot/internal/pick"
)

// fakeCatalog is a searchable source with canned results.
type fakeCatalog struct {
	mu       sync.Mutex
	results  []pick.Result
	byID     map[string]pick.Result
	delay    time.Duration
	err      error
	searches int
	queries  []string
}

func (f *fakeCatalog) Pick(context.Context, mood.Mood, pick.Filters) (pick.Result, error) {
	return pick.Result{}, pick.ErrNoResults
}

func (f *fakeCatalog) Airing(context.Context, string) (pick.Airing, error) {
	return pick.Airing{}, nil
}

func (f *fakeCatalog) Search(ctx context.Context, q string) ([]pick.Result, error) {
	f.mu.Lock()
	f.searches++
	f.queries = append(f.queries, q)
	f.mu.Unlock()
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.results, f.err
}

func (f *fakeCatalog) Lookup(_ context.Context, id string) (pick.Result, error) {
	if r, ok := f.byID[id]; ok {
		return r, nil
	}
	return pick.Result{}, pick.ErrNoResults
}

func (f *fakeCatalog) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.searches
}

func searchBot(t *testing.T) (*testBot, *fakeCatalog, *fakeCatalog) {
	t.Helper()
	tb := newTestBot(t)
	anime := &fakeCatalog{results: []pick.Result{
		{ID: "anilist:1", Kind: pick.Anime, Title: "A1"}, {ID: "anilist:2", Kind: pick.Anime, Title: "A2"},
	}}
	shows := &fakeCatalog{results: []pick.Result{{ID: "tmdb:tv:1", Kind: pick.Show, Title: "S1"}}}
	tb.sources = map[pick.Kind]pick.Source{pick.Anime: anime, pick.Show: shows}
	tb.kinds = []pick.Kind{pick.Anime, pick.Show}
	tb.search = newSearcher()
	return tb, anime, shows
}

func titles(rs []pick.Result) string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Title)
	}
	return strings.Join(out, ",")
}

func TestSearchInterleavesAndCaches(t *testing.T) {
	tb, anime, shows := searchBot(t)
	got := tb.searchTitles(ctx, "Frieren", tb.kinds, time.Second)
	if titles(got) != "A1,S1,A2" {
		t.Errorf("want each kind's best first, got %s", titles(got))
	}
	if anime.queries[0] != "frieren" {
		t.Errorf("query should be normalized: %q", anime.queries[0])
	}

	again := tb.searchTitles(ctx, "  FRIEREN ", tb.kinds, time.Second)
	if titles(again) != "A1,S1,A2" || anime.count() != 1 || shows.count() != 1 {
		t.Errorf("repeat should come from the cache: %s, %d/%d searches", titles(again), anime.count(), shows.count())
	}
}

func TestSearchNeedsThreeCharacters(t *testing.T) {
	tb, anime, _ := searchBot(t)
	if got := tb.searchTitles(ctx, " fr ", tb.kinds, time.Second); len(got) != 0 || anime.count() != 0 {
		t.Errorf("short queries shouldn't search: %v", got)
	}
}

func TestSearchSkipsSlowAndFailingSources(t *testing.T) {
	tb, anime, shows := searchBot(t)
	anime.delay = time.Second
	start := time.Now()
	got := tb.searchTitles(ctx, "frieren", tb.kinds, 50*time.Millisecond)
	if time.Since(start) > 500*time.Millisecond {
		t.Error("should give up on a slow source at the timeout")
	}
	if titles(got) != "S1" {
		t.Errorf("want the fast source's results, got %s", titles(got))
	}

	shows.err = &pick.RateLimitError{Source: "TMDB"}
	anime.delay = 0
	got = tb.searchTitles(ctx, "severance", tb.kinds, time.Second)
	if titles(got) != "A1,A2" {
		t.Errorf("rate-limited source should be skipped, got %s", titles(got))
	}
	shows.err = nil
	tb.searchTitles(ctx, "another", tb.kinds, time.Second)
	if shows.count() != 2 {
		t.Errorf("a rate-limited kind should pause, but searched %d times", shows.count())
	}
}

func TestSearchBudget(t *testing.T) {
	tb, anime, shows := searchBot(t)
	for n := 0; n < searchBudgets[pick.Anime]+5; n++ {
		tb.searchTitles(ctx, "query "+strings.Repeat("x", n), tb.kinds, time.Second)
	}
	if anime.count() != searchBudgets[pick.Anime] {
		t.Errorf("anime searches should stop at the budget: %d", anime.count())
	}
	if shows.count() != searchBudgets[pick.Anime]+5 {
		t.Errorf("shows aren't capped: %d", shows.count())
	}
	tb.at(time.Minute + time.Second)
	tb.searchTitles(ctx, "fresh query", tb.kinds, time.Second)
	if anime.count() != searchBudgets[pick.Anime]+1 {
		t.Errorf("the budget should refill after a minute: %d", anime.count())
	}
}

func TestChoiceLabel(t *testing.T) {
	r := pick.Result{Title: "Frieren", Kind: pick.Anime, Ongoing: true, Fields: []pick.Field{{Name: "Year", Value: "2023"}}}
	if got := choiceLabel(r); got != "Frieren (2023) · Anime · Airing" {
		t.Errorf("got %q", got)
	}
	r.Title = strings.Repeat("long ", 40)
	got := choiceLabel(r)
	if n := len([]rune(got)); n > 100 || !strings.HasSuffix(got, "(2023) · Anime · Airing") {
		t.Errorf("long title: %d chars, %q", n, got)
	}
}

func TestFollowLooksUpUncachedTitle(t *testing.T) {
	tb, anime, _ := searchBot(t)
	newShow := pick.Result{ID: "anilist:77", Kind: pick.Anime, Title: "Brand New", Ongoing: true}
	anime.byID = map[string]pick.Result{newShow.ID: newShow}

	i := &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{User: &discordgo.User{ID: "9"}}}
	e, comps := tb.Bot.follow(ctx, i, list{Scope: "user:9"}, newShow.ID)
	if got := embedText(e); e.Color != colorSuccess || !strings.Contains(got, "Following Brand New") || !strings.Contains(got, "Pings: By DM") || !strings.Contains(got, "Next up: No date yet") {
		t.Fatalf("got %q", got)
	}
	if ids := buttonIDs(groupReply{Components: comps}); len(ids) != 1 || ids[0] != unfollowPrefix+newShow.ID {
		t.Errorf("buttons: %v", ids)
	}
	if e, _ := tb.Bot.follow(ctx, i, list{Scope: "user:9"}, newShow.ID); !strings.Contains(e.Title, "Already following") {
		t.Errorf("again: %q", e.Title)
	}
	if r, ok, _ := tb.store.Item(ctx, newShow.ID); !ok || r.Title != "Brand New" {
		t.Error("the looked-up title should be cached")
	}
	if ok, _ := tb.store.IsFollowing(ctx, "user:9", newShow.ID, "9"); !ok {
		t.Error("should be following")
	}

	if e, _ := tb.Bot.follow(ctx, i, list{Scope: "user:9"}, "anilist:404"); e.Color != colorError || !strings.Contains(e.Description, "Couldn't find") {
		t.Errorf("unknown title: %+v", e)
	}
}

func TestSearchCommandFitsDiscordLimits(t *testing.T) {
	b := &Bot{kinds: []pick.Kind{pick.Anime}}
	found := false
	for _, c := range b.commands() {
		if c.Name == "search" {
			found = true
			if !c.Options[0].Autocomplete || !c.Options[0].Required {
				t.Error("search title should be required and autocompleted")
			}
		}
	}
	if !found {
		t.Error("no /search command")
	}
}
