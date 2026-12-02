package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/mood"
	"github.com/elliepup/telliebot/internal/pick"
)

const (
	// minSearchLen is how much has to be typed before autocomplete searches
	// the catalogs. Shorter queries only match the watchlist.
	minSearchLen = 3
	// autocompleteTimeout leaves room inside Discord's 3-second limit.
	autocompleteTimeout = 2500 * time.Millisecond
	// commandSearchTimeout is for /search run without picking a suggestion.
	commandSearchTimeout = 8 * time.Second
	searchCacheSize      = 200
	searchCacheTTL       = 10 * time.Minute
)

// searchBudgets cap catalog searches per minute, per kind. Autocomplete
// fires on nearly every keystroke, and AniList allows about 30 requests a
// minute that picks and schedule checks also need. Kinds not listed aren't
// capped.
var searchBudgets = map[pick.Kind]int{pick.Anime: 15}

// budget is a sliding-window limit of n events per window.
type budget struct {
	mu     sync.Mutex
	n      int
	window time.Duration
	times  []time.Time
	paused time.Time // set after a 429, until the source said to retry
}

func (bg *budget) allow(now time.Time) bool {
	bg.mu.Lock()
	defer bg.mu.Unlock()
	if now.Before(bg.paused) {
		return false
	}
	cut := 0
	for cut < len(bg.times) && now.Sub(bg.times[cut]) >= bg.window {
		cut++
	}
	bg.times = bg.times[cut:]
	if bg.n > 0 && len(bg.times) >= bg.n {
		return false
	}
	bg.times = append(bg.times, now)
	return true
}

func (bg *budget) pause(until time.Time) {
	bg.mu.Lock()
	defer bg.mu.Unlock()
	if until.After(bg.paused) {
		bg.paused = until
	}
}

// searcher holds the search cache and budgets.
type searcher struct {
	cache   *pick.Cache[[]pick.Result]
	mu      sync.Mutex
	budgets map[pick.Kind]*budget
}

func newSearcher() *searcher {
	return &searcher{
		cache:   pick.NewCache[[]pick.Result](searchCacheSize, searchCacheTTL),
		budgets: map[pick.Kind]*budget{},
	}
}

func (s *searcher) budget(k pick.Kind) *budget {
	s.mu.Lock()
	defer s.mu.Unlock()
	bg, ok := s.budgets[k]
	if !ok {
		bg = &budget{n: searchBudgets[k], window: time.Minute}
		s.budgets[k] = bg
	}
	return bg
}

// normalizeQuery is the cache key form of a query.
func normalizeQuery(q string) string {
	return strings.Join(strings.Fields(strings.ToLower(q)), " ")
}

// searchTitles searches every given kind that supports it, in parallel,
// and returns the matches interleaved so each kind's best hits come first.
// Kinds that fail, run out of budget, or miss the timeout are left out:
// partial results beat none for autocomplete.
func (b *Bot) searchTitles(ctx context.Context, query string, kinds []pick.Kind, timeout time.Duration) []pick.Result {
	q := normalizeQuery(query)
	if len([]rune(q)) < minSearchLen || b.search == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	lists := make([][]pick.Result, len(kinds))
	var wg sync.WaitGroup
	for n, k := range kinds {
		src, ok := b.sources[k].(pick.Searcher)
		if !ok {
			continue
		}
		key := string(k) + "|" + q
		if rs, ok := b.search.cache.Get(key); ok {
			lists[n] = rs
			continue
		}
		bg := b.search.budget(k)
		if !bg.allow(b.now()) {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			rs, err := src.Search(ctx, q)
			var rl *pick.RateLimitError
			switch {
			case errors.As(err, &rl):
				bg.pause(b.now().Add(max(rl.RetryAfter, 10*time.Second)))
				slog.Info("search rate-limited", "kind", k)
			case err != nil:
				slog.Warn("search", "kind", k, "err", err)
			default:
				b.search.cache.Put(key, rs)
				lists[n] = rs
			}
		}()
	}
	wg.Wait()
	return interleave(lists)
}

// interleave merges lists round-robin: the first of each, then the second
// of each, and so on.
func interleave(lists [][]pick.Result) []pick.Result {
	var out []pick.Result
	for n := 0; ; n++ {
		added := false
		for _, l := range lists {
			if n < len(l) {
				out = append(out, l[n])
				added = true
			}
		}
		if !added {
			return out
		}
	}
}

// choiceLabel is how a title shows in autocomplete: "Frieren (2023) ·
// Anime · Airing". Airing is only shown when the source said so.
func choiceLabel(r pick.Result) string {
	suffix := ""
	for _, f := range r.Fields {
		if f.Name == "Year" {
			suffix += " (" + f.Value + ")"
		}
	}
	suffix += " · " + r.Kind.Label()
	if r.Ongoing {
		suffix += " · Airing"
	}
	// Discord allows 100 characters; shorten the title, not the suffix.
	return truncate(r.Title, 100-len([]rune(suffix))) + suffix
}

// lookup fetches a title in full from its source and caches it. Sources
// that can't look titles up fall back to the cache.
func (b *Bot) lookup(ctx context.Context, key string) (pick.Result, error) {
	kind, ok := kindOfID(key)
	if !ok {
		return pick.Result{}, pick.ErrNoResults
	}
	src, ok := b.sources[kind].(pick.Lookuper)
	if !ok {
		r, found, err := b.store.Item(ctx, key)
		if err == nil && !found {
			err = pick.ErrNoResults
		}
		return r, err
	}
	r, err := src.Lookup(ctx, key)
	if err != nil {
		return r, err
	}
	if err := b.store.SaveItem(ctx, r); err != nil {
		slog.Warn("cache item", "id", r.ID, "err", err)
	}
	return r, nil
}

// item returns a title from the cache, looking it up if it's not there yet
// (a search result that was never picked).
func (b *Bot) item(ctx context.Context, key string) (pick.Result, error) {
	r, ok, err := b.store.Item(ctx, key)
	if err != nil || ok {
		return r, err
	}
	return b.lookup(ctx, key)
}

// handleSearch shows a title's card from /search. value is a title ID when
// a suggestion was picked, otherwise whatever was typed.
func (b *Bot) handleSearch(i *discordgo.InteractionCreate, l list, value string) {
	if !b.ack(i, discordgo.InteractionResponseDeferredChannelMessageWithSource) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*pickTimeout)
	defer cancel()

	value = strings.TrimSpace(value)
	key := value
	if _, ok := kindOfID(value); !ok {
		rs := b.searchTitles(ctx, value, b.kinds, commandSearchTimeout)
		if len(rs) == 0 {
			b.reply(i, labelEmbed(searchMissEmbed(value), l), nil)
			return
		}
		key = rs[0].ID
	}

	res, err := b.lookup(ctx, key)
	if err != nil {
		slog.Warn("look up title", "id", key, "err", err)
		b.reply(i, labelEmbed(lookupErrorEmbed(err), l), nil)
		return
	}

	saved, err := b.store.InWatchlist(ctx, l.Scope, res.ID)
	if err != nil {
		slog.Warn("check watchlist", "err", err)
	}
	components := []discordgo.MessageComponent{discordgo.ActionsRow{Components: resultButtons(res, saved, l.Token)}}
	if res.Ongoing {
		components = append(components, followRow(res, l.Token))
	}
	content := l.Note
	edit := &discordgo.WebhookEdit{
		Content:    &content,
		Embeds:     &[]*discordgo.MessageEmbed{labelEmbed(searchEmbed(res), l)},
		Components: &components,
	}
	if _, err := b.s.InteractionResponseEdit(i.Interaction, edit); err != nil {
		slog.Error("render search result", "err", err)
	}
}

// searchEmbed is the usual card with a footer saying it came from search.
func searchEmbed(r pick.Result) *discordgo.MessageEmbed {
	e := toEmbed(r, mood.Surprise, request{})
	footer := []string{"🔍 Search", r.Kind.Label()}
	if r.Ongoing {
		footer = append(footer, "Airing")
	}
	footer = append(footer, "via "+r.Source)
	e.Footer = &discordgo.MessageEmbedFooter{Text: strings.Join(footer, " · ")}
	return e
}

// searchMissEmbed says nothing matched a search, and what to try.
func searchMissEmbed(query string) *discordgo.MessageEmbed {
	e := warnEmbed("🔍 Nothing found", fmt.Sprintf("Nothing matched “%s”.", escape(truncate(query, 100))))
	return withHint(e, "Check the spelling, or pick a suggestion as you type")
}
