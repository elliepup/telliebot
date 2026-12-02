package bot

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/pick"
	"github.com/elliepup/telliebot/internal/storage"
)

func TestTwoEpisodesOfOneShowKeepBothCards(t *testing.T) {
	tb := newTestBot(t)
	tb.store.SetChannel(ctx, guild, "c1")
	tb.follow(t, guild, frieren.ID, "u1")
	tb.anime.airing[frieren.ID] = pick.Airing{Upcoming: []pick.Episode{{Number: 7, AirsAt: start}, {Number: 8, AirsAt: start}}}
	tb.refreshStale(ctx)
	tb.announceDue(ctx)
	got := tb.discord.take()
	if len(got) != 1 || len(got[0].msg.Embeds) != 2 {
		t.Fatalf("want one message with two cards, got %+v", got)
	}
	a, b := got[0].msg.Embeds[0], got[0].msg.Embeds[1]
	if a.URL != frieren.URL || b.URL != "" {
		t.Errorf("only the first card keeps the shared URL, or Discord merges them: %q %q", a.URL, b.URL)
	}
	// The card itself isn't changed for other messages.
	if e := episodeEmbed(frieren, pick.Episode{Number: 8}); e.URL != frieren.URL {
		t.Error("episodeEmbed lost its URL")
	}
}

func TestDistinctURLsCopies(t *testing.T) {
	a := &discordgo.MessageEmbed{URL: "x", Title: "a"}
	b := &discordgo.MessageEmbed{URL: "x", Title: "b"}
	c := &discordgo.MessageEmbed{Title: "c"}
	out := distinctURLs([]*discordgo.MessageEmbed{a, b, c, b})
	if out[0] != a || out[1].URL != "" || out[1].Title != "b" || out[2] != c || out[3].URL != "" {
		t.Errorf("got %+v", out)
	}
	if b.URL != "x" {
		t.Error("the original card was changed")
	}
}

func TestFixedPermissionsBringAlertsBack(t *testing.T) {
	tb := newTestBot(t)
	tb.store.SetChannel(ctx, guild, "c1")
	tb.store.MarkChannelFailed(ctx, guild, "c1", storage.ChannelPermissions, start)
	tb.follow(t, guild, frieren.ID, "u1")

	all := int64(discordgo.PermissionViewChannel | discordgo.PermissionSendMessages | discordgo.PermissionEmbedLinks)
	tb.permsIn = func(string) (int64, bool) { return discordgo.PermissionViewChannel, true }
	got := tb.airNow(t)
	if len(got) != 1 || got[0].channel != "dm-u1" {
		t.Fatalf("still missing permissions, so a DM: %+v", got)
	}

	// Someone fixes the permissions; the next episode goes to the channel.
	tb.permsIn = func(string) (int64, bool) { return all, true }
	tb.at(time.Hour)
	tb.anime.airing[frieren.ID] = pick.Airing{Upcoming: []pick.Episode{{Number: 8, AirsAt: start.Add(time.Hour)}}}
	tb.store.SaveAiring(ctx, frieren.ID, tb.anime.airing[frieren.ID], tb.now())
	tb.announceDue(ctx)
	got = tb.discord.take()
	if len(got) != 1 || got[0].channel != "c1" {
		t.Errorf("want the channel again, got %+v", got)
	}
	if st, _ := tb.store.Settings(ctx, guild); st.ChannelError != "" {
		t.Errorf("failure should be cleared: %+v", st)
	}
}

func TestDeletedChannelStaysBroken(t *testing.T) {
	tb := newTestBot(t)
	tb.store.SetChannel(ctx, guild, "c1")
	tb.store.MarkChannelFailed(ctx, guild, "c1", storage.ChannelDeleted, start)
	tb.permsIn = func(string) (int64, bool) { return discordgo.PermissionAdministrator, true }
	st, _ := tb.store.Settings(ctx, guild)
	tb.recheckChannel(ctx, guild, &st)
	if st.ChannelError != storage.ChannelDeleted {
		t.Error("a deleted channel needs a new one picked")
	}
}

func TestBusyVoteFitsDiscordLimits(t *testing.T) {
	v := &vote{
		options: []pick.Result{frieren, severance, frieren, severance, frieren},
		ballots: map[string]int{}, names: map[string]string{},
	}
	for n := range 200 {
		id := fmt.Sprintf("u%d", n)
		v.order = append(v.order, id)
		v.ballots[id] = n % len(v.options)
		v.names[id] = strings.Repeat("*", 40) // escapes to 80 characters
	}
	content, _, _ := v.activeView()
	if n := len([]rune(content)); n > 2000 {
		t.Errorf("active vote content is %d characters", n)
	}
	if !strings.Contains(content, "and 180 more") {
		t.Errorf("should count the rest: %q", content[len(content)-40:])
	}
	content, embeds, _ := v.finalView(func(int) int { return 0 })
	if n := len([]rune(content)); n > 2000 {
		t.Errorf("result content is %d characters", n)
	}
	total := 0
	for _, e := range embeds {
		if n := len([]rune(e.Description)); n > 4096 {
			t.Errorf("embed %q description is %d characters", e.Title, n)
		}
		total += embedSize(e)
	}
	if total > maxEmbedTotal {
		t.Errorf("result embeds are %d characters", total)
	}
}

func TestNameList(t *testing.T) {
	if got := nameList([]string{"a_b", "c"}, 5); got != `a\_b, c` {
		t.Errorf("got %q", got)
	}
	if got := nameList([]string{"a", "b", "c"}, 2); got != "a, b and 1 more" {
		t.Errorf("got %q", got)
	}
	if got := nameList([]string{"a", "b"}, 0); got != "a and 1 more" {
		t.Errorf("at least one name: %q", got)
	}
}
