package bot

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/pick"
)

func TestNextEpisodesSkipsAiredAndOtherScopes(t *testing.T) {
	tb := newTestBot(t)
	tb.follow(t, guild, frieren.ID, "u1")
	tb.follow(t, guild, severance.ID, "u2")
	tb.anime.airing[frieren.ID] = pick.Airing{Upcoming: []pick.Episode{
		{Number: 6, AirsAt: start.Add(-time.Hour)},
		{Number: 8, AirsAt: start.Add(48 * time.Hour)},
		{Number: 7, AirsAt: start.Add(24 * time.Hour)},
	}}
	tb.refreshStale(ctx)

	next, err := tb.nextEpisodes(ctx, guild, start)
	if err != nil {
		t.Fatal(err)
	}
	if ep, ok := next[frieren.ID]; !ok || ep.Number != 7 {
		t.Errorf("Frieren: got %+v", next[frieren.ID])
	}
	if _, ok := next[severance.ID]; ok {
		t.Error("Severance has no known episode")
	}
	if next, _ := tb.nextEpisodes(ctx, "guild:other", start); len(next) != 0 {
		t.Errorf("other scope: %+v", next)
	}
}

func TestFollowingView(t *testing.T) {
	quiet := pick.Result{ID: "anilist:2", Kind: pick.Anime, Title: "Quiet Show"}
	next := map[string]pick.Episode{
		severance.ID: {Season: 3, Number: 2, AirsAt: start.Add(72 * time.Hour), DateOnly: true},
		frieren.ID:   {Number: 7, AirsAt: start.Add(24 * time.Hour)},
	}
	// Followed returns titles by name.
	e, comps := followingView([]pick.Result{frieren, quiet, severance}, next, list{Scope: guild})

	lines := strings.Split(e.Description, "\n")
	if len(lines) != 3 ||
		!strings.HasPrefix(lines[0], "[**Frieren**](https://anilist.co/anime/154587) · Episode 7 <t:") ||
		!strings.HasPrefix(lines[1], "**Severance** · S3E2 on <t:") ||
		lines[2] != "**Quiet Show** · no date yet" {
		t.Errorf("lines: %q", lines)
	}
	if e.Color != colorInfo || e.Title != "🔔 You're following" || !strings.HasPrefix(e.Footer.Text, "3 titles") {
		t.Errorf("card: %+v %+v", e, e.Footer)
	}

	menu := comps[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if menu.CustomID != unfollowSelectID || len(menu.Options) != 3 || menu.Options[0].Value != frieren.ID || menu.MaxValues != 3 {
		t.Errorf("menu: %+v", menu)
	}

	g := list{Scope: "group:7", Token: "g7", Name: "Family"}
	e, comps = followingView([]pick.Result{frieren}, nil, g)
	if e.Title != "🔔 You're following in Family" || !strings.HasPrefix(e.Footer.Text, "👥 Family · ") {
		t.Errorf("group card: %+v", e)
	}
	if id := comps[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu).CustomID; id != "unfollowsel:g7:" {
		t.Errorf("group menu: %q", id)
	}
	if tok, rest := splitList(strings.TrimPrefix("unfollowsel:g7:", unfollowSelectID)); tok != "g7" || rest != "" {
		t.Errorf("token round trip: %q %q", tok, rest)
	}
}

func TestFollowingViewEmpty(t *testing.T) {
	e, comps := followingView(nil, nil, list{Scope: guild})
	if comps != nil || e.Description != "Nothing yet." || !strings.Contains(e.Footer.Text, "/follow") {
		t.Errorf("got %+v, %v", e, comps)
	}
}

func TestFollowingViewFitsDiscordLimits(t *testing.T) {
	var follows []pick.Result
	next := map[string]pick.Episode{}
	for n := range 60 {
		r := pick.Result{
			ID:    fmt.Sprintf("anilist:%d", n),
			Kind:  pick.Anime,
			Title: strings.Repeat("*", 300),
			URL:   "https://anilist.co/anime/" + strings.Repeat("9", 200),
		}
		follows = append(follows, r)
		next[r.ID] = pick.Episode{Season: 12, Number: 1000, AirsAt: start.Add(time.Duration(n) * time.Hour)}
	}
	e, comps := followingView(follows, next, list{Scope: "group:1", Token: "g1", Name: strings.Repeat("x", maxGroupNameLen)})
	if len(e.Description) > 4096 || embedSize(e) > maxEmbedTotal || len([]rune(e.Title)) > maxEmbedTitle {
		t.Errorf("description %d, total %d, title %d", len(e.Description), embedSize(e), len([]rune(e.Title)))
	}
	menu := comps[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	shown := strings.Count(e.Description, "\n") + 1
	if len(menu.Options) > 25 || len(menu.Options) != shown || menu.MaxValues != shown {
		t.Errorf("%d options for %d lines", len(menu.Options), shown)
	}
	if !strings.Contains(e.Footer.Text, fmt.Sprintf("Showing %d of 60", shown)) {
		t.Errorf("footer: %q", e.Footer.Text)
	}
	for _, o := range menu.Options {
		if len([]rune(o.Label)) > 100 {
			t.Errorf("label is %d chars", len([]rune(o.Label)))
		}
	}
}
