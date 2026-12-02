package bot

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/pick"
	"github.com/elliepup/telliebot/internal/storage"
)

var (
	dandadan   = pick.Result{ID: "anilist:171018", Kind: pick.Anime, Title: "Dandadan", Ongoing: true}
	apothecary = pick.Result{ID: "anilist:161645", Kind: pick.Anime, Title: "The Apothecary Diaries", Ongoing: true}
)

// airTogether schedules an episode of each title at the same time and
// announces what's due.
func (tb *testBot) airTogether(t *testing.T, titles ...pick.Result) []sent {
	t.Helper()
	for _, r := range titles {
		tb.anime.airing[r.ID] = pick.Airing{Upcoming: []pick.Episode{{Number: 3, AirsAt: start}}}
		if err := tb.store.SaveAiring(ctx, r.ID, tb.anime.airing[r.ID], start.Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	tb.announceDue(ctx)
	return tb.discord.take()
}

// save stores titles so they can be followed.
func (tb *testBot) save(t *testing.T, titles ...pick.Result) {
	t.Helper()
	for _, r := range titles {
		if err := tb.store.SaveItem(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
}

func cardTitles(m *discordgo.MessageSend) []string {
	var out []string
	for _, e := range m.Embeds {
		out = append(out, strings.SplitN(e.Title, " · ", 2)[0])
	}
	return out
}

func TestCombinesDMs(t *testing.T) {
	tb := newTestBot(t)
	tb.store.SetChannel(ctx, guild, "c1")
	tb.save(t, dandadan, apothecary)
	tb.follow(t, guild, frieren.ID, "u1", "u2")
	tb.follow(t, guild, dandadan.ID, "u1")
	tb.follow(t, guild, apothecary.ID, "u2")
	for _, u := range []string{"u1", "u2"} {
		tb.store.SetNotifyMode(ctx, u, guild, storage.NotifyDM)
	}

	got := tb.airTogether(t, frieren, dandadan, apothecary)
	if len(got) != 2 {
		t.Fatalf("want one DM each, got %d: %+v", len(got), got)
	}
	want := map[string][]string{
		"dm-u1": {"Frieren", "Dandadan"},
		"dm-u2": {"Frieren", "The Apothecary Diaries"},
	}
	for _, m := range got {
		if titles := cardTitles(m.msg); !slices.Equal(titles, want[m.channel]) {
			t.Errorf("%s got %v, want %v", m.channel, titles, want[m.channel])
		}
	}
}

func TestCombinesChannelMessage(t *testing.T) {
	tb := newTestBot(t)
	tb.store.SetChannel(ctx, guild, "c1")
	tb.save(t, dandadan, apothecary)
	tb.follow(t, guild, frieren.ID, "u1", "u2")
	tb.follow(t, guild, dandadan.ID, "u1", "u3")
	tb.follow(t, guild, apothecary.ID, "u4")
	// u4 is on DMs only, so Apothecary's card stays out of the channel.
	tb.store.SetNotifyMode(ctx, "u4", guild, storage.NotifyDM)
	// u1 is on both: one DM and one mention.
	tb.store.SetNotifyMode(ctx, "u1", guild, storage.NotifyBoth)

	got := tb.airTogether(t, frieren, dandadan, apothecary)
	var channel []sent
	dms := map[string][]string{}
	for _, m := range got {
		if m.channel == "c1" {
			channel = append(channel, m)
		} else {
			dms[m.channel] = cardTitles(m.msg)
		}
	}
	if len(channel) != 1 {
		t.Fatalf("want one channel message, got %d", len(channel))
	}
	m := channel[0].msg
	if m.Content != "<@u1> <@u2> <@u3>" || !slices.Equal(m.AllowedMentions.Users, []string{"u1", "u2", "u3"}) {
		t.Errorf("mentions: %q %v", m.Content, m.AllowedMentions.Users)
	}
	if titles := cardTitles(m); !slices.Equal(titles, []string{"Frieren", "Dandadan"}) {
		t.Errorf("channel cards: %v", titles)
	}
	if len(dms) != 2 || !slices.Equal(dms["dm-u1"], []string{"Frieren", "Dandadan"}) || !slices.Equal(dms["dm-u4"], []string{"The Apothecary Diaries"}) {
		t.Errorf("DMs: %v", dms)
	}
}

func TestSplitsPastTenCards(t *testing.T) {
	tb := newTestBot(t)
	tb.store.SetChannel(ctx, guild, "c1")
	var titles []pick.Result
	for k := range 12 {
		r := pick.Result{ID: fmt.Sprintf("anilist:%d", 900+k), Kind: pick.Anime, Title: fmt.Sprintf("Show %02d", k), Ongoing: true}
		titles = append(titles, r)
		tb.save(t, r)
		tb.follow(t, guild, r.ID, "u1")
	}
	for _, r := range titles {
		tb.follow(t, dm, r.ID, "9")
	}

	got := tb.airTogether(t, titles...)
	byChannel := map[string][]int{}
	for _, m := range got {
		byChannel[m.channel] = append(byChannel[m.channel], len(m.msg.Embeds))
	}
	if !slices.Equal(byChannel["c1"], []int{10, 2}) {
		t.Errorf("channel: %v", byChannel["c1"])
	}
	if !slices.Equal(byChannel["dm-9"], []int{10, 2}) {
		t.Errorf("own list: %v", byChannel["dm-9"])
	}
	// The second channel message has no one to mention.
	for _, m := range got {
		if m.channel == "c1" && len(m.msg.Embeds) == 2 && m.msg.Content != "" {
			t.Errorf("second message: %q", m.msg.Content)
		}
	}
}

func TestBrokenChannelDMsCombinedCards(t *testing.T) {
	tb := newTestBot(t)
	tb.store.SetChannel(ctx, guild, "c1")
	tb.save(t, dandadan, apothecary)
	tb.follow(t, guild, frieren.ID, "u1")
	tb.follow(t, guild, dandadan.ID, "u1")
	tb.discord.broken = map[string]int{"c1": discordgo.ErrCodeUnknownChannel}
	got := tb.airTogether(t, frieren, dandadan)
	if len(got) != 1 || got[0].channel != "dm-u1" || !slices.Equal(cardTitles(got[0].msg), []string{"Frieren", "Dandadan"}) {
		t.Errorf("got %+v", got)
	}
}

func TestTenCardsFitDiscordLimits(t *testing.T) {
	r := pick.Result{Title: strings.Repeat("W", 300), Kind: pick.Anime, URL: "https://example.com/" + strings.Repeat("x", 200), ImageURL: "https://example.com/i.png"}
	e := pick.Episode{Season: 99, Number: 9999, Name: strings.Repeat("*", 500), AirsAt: start}
	total := 0
	for range maxCards {
		c := episodeEmbed(r, e)
		if n := len([]rune(c.Title)); n > maxEmbedTitle {
			t.Errorf("title is %d chars", n)
		}
		total += embedSize(c)
	}
	if total > maxEmbedTotal {
		t.Errorf("10 cards are %d chars, over Discord's %d", total, maxEmbedTotal)
	}
}
