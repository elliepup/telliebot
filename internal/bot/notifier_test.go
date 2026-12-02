package bot

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/mood"
	"github.com/elliepup/telliebot/internal/pick"
	"github.com/elliepup/telliebot/internal/storage"
)

type sent struct {
	channel string
	msg     *discordgo.MessageSend
}

// fakeDiscord records messages instead of sending them.
type fakeDiscord struct {
	mu   sync.Mutex
	sent []sent
	// closed are users whose DMs are closed to the bot.
	closed map[string]bool
	// down makes every send fail, like a network error.
	down bool
	// broken are channels that refuse posts, with Discord's error code.
	broken map[string]int
	// members lists who's in each server. With none set, everyone is.
	members map[string][]string
}

func (f *fakeDiscord) GuildMember(guild, user string, _ ...discordgo.RequestOption) (*discordgo.Member, error) {
	if f.members == nil || slices.Contains(f.members[guild], user) {
		return &discordgo.Member{User: &discordgo.User{ID: user}}, nil
	}
	return nil, &discordgo.RESTError{
		Response: &http.Response{Status: "404 Not Found"},
		Message:  &discordgo.APIErrorMessage{Code: discordgo.ErrCodeUnknownMember},
	}
}

func (f *fakeDiscord) ChannelMessageSendComplex(ch string, m *discordgo.MessageSend, _ ...discordgo.RequestOption) (*discordgo.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, errors.New("connection reset")
	}
	if code, ok := f.broken[ch]; ok {
		return nil, &discordgo.RESTError{
			Response: &http.Response{Status: "403 Forbidden"},
			Message:  &discordgo.APIErrorMessage{Code: code},
		}
	}
	if u, ok := strings.CutPrefix(ch, "dm-"); ok && f.closed[u] {
		return nil, &discordgo.RESTError{
			Response: &http.Response{Status: "403 Forbidden"},
			Message:  &discordgo.APIErrorMessage{Code: discordgo.ErrCodeCannotSendMessagesToThisUser, Message: "Cannot send messages to this user"},
		}
	}
	f.sent = append(f.sent, sent{ch, m})
	return &discordgo.Message{}, nil
}

func (f *fakeDiscord) UserChannelCreate(id string, _ ...discordgo.RequestOption) (*discordgo.Channel, error) {
	return &discordgo.Channel{ID: "dm-" + id}, nil
}

func (f *fakeDiscord) take() []sent {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.sent
	f.sent = nil
	return out
}

// fakeAiring is a source with a fixed schedule per title.
type fakeAiring struct {
	airing map[string]pick.Airing
	err    error
	calls  int
}

func (f *fakeAiring) Pick(context.Context, mood.Mood, pick.Filters) (pick.Result, error) {
	return pick.Result{}, pick.ErrNoResults
}

func (f *fakeAiring) Airing(_ context.Context, id string) (pick.Airing, error) {
	f.calls++
	if f.err != nil {
		return pick.Airing{}, f.err
	}
	return f.airing[id], nil
}

var (
	ctx       = context.Background()
	guild     = "guild:1"
	dm        = "user:9"
	frieren   = pick.Result{ID: "anilist:154587", Kind: pick.Anime, Title: "Frieren", URL: "https://anilist.co/anime/154587", Ongoing: true}
	severance = pick.Result{ID: "tmdb:tv:95396", Kind: pick.Show, Title: "Severance", Ongoing: true}
	// start is a Sunday morning, UTC.
	start = time.Date(2027, 1, 10, 9, 0, 0, 0, time.UTC)
)

type testBot struct {
	*Bot
	discord *fakeDiscord
	anime   *fakeAiring
	shows   *fakeAiring
	clock   *time.Time
}

func newTestBot(t *testing.T) *testBot {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	clock := start
	tb := &testBot{
		discord: &fakeDiscord{},
		anime:   &fakeAiring{airing: map[string]pick.Airing{}},
		shows:   &fakeAiring{airing: map[string]pick.Airing{}},
		clock:   &clock,
	}
	tb.Bot = &Bot{
		store:   store,
		sources: map[pick.Kind]pick.Source{pick.Anime: tb.anime, pick.Show: tb.shows},
		msg:     tb.discord,
		now:     func() time.Time { return *tb.clock },
	}
	for _, r := range []pick.Result{frieren, severance} {
		if err := store.SaveItem(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	return tb
}

func (tb *testBot) follow(t *testing.T, scope, key string, users ...string) {
	t.Helper()
	for _, u := range users {
		if _, err := tb.store.Follow(ctx, scope, key, u); err != nil {
			t.Fatal(err)
		}
	}
}

func (tb *testBot) at(d time.Duration) { *tb.clock = start.Add(d) }

func TestDueTime(t *testing.T) {
	exact := pick.Episode{AirsAt: start}
	if !dueTime(exact, time.UTC).Equal(start) {
		t.Error("exact episodes are due when they air")
	}
	ny, _ := time.LoadLocation("America/New_York")
	day := pick.Episode{AirsAt: time.Date(2027, 1, 16, 0, 0, 0, 0, time.UTC), DateOnly: true}
	want := time.Date(2027, 1, 16, 17, 0, 0, 0, time.UTC) // noon EST
	if got := dueTime(day, ny); !got.Equal(want) {
		t.Errorf("date-only in New York: got %v, want %v", got, want)
	}
}

func TestAnnouncesOnceToGuildChannelWithMentions(t *testing.T) {
	tb := newTestBot(t)
	tb.follow(t, guild, frieren.ID, "u1", "u2")
	tb.store.SetChannel(ctx, guild, "c1")
	tb.anime.airing[frieren.ID] = pick.Airing{Upcoming: []pick.Episode{{Number: 7, AirsAt: start.Add(time.Hour)}}}

	tb.refreshStale(ctx)
	tb.announceDue(ctx)
	if got := tb.discord.take(); len(got) != 0 {
		t.Fatalf("nothing is due yet, sent %d", len(got))
	}

	tb.at(time.Hour + time.Minute)
	tb.announceDue(ctx)
	got := tb.discord.take()
	if len(got) != 1 {
		t.Fatalf("want one message, got %d", len(got))
	}
	m := got[0]
	if m.channel != "c1" || m.msg.Content != "<@u1> <@u2>" {
		t.Errorf("got channel %q content %q", m.channel, m.msg.Content)
	}
	if users := m.msg.AllowedMentions.Users; len(users) != 2 {
		t.Errorf("only followers may be pinged: %v", users)
	}
	if e := m.msg.Embeds[0]; !strings.Contains(e.Title, "Frieren · Episode 7 just aired") || e.URL != frieren.URL {
		t.Errorf("embed: %q %q", e.Title, e.URL)
	}

	tb.at(time.Hour + 2*time.Minute)
	tb.announceDue(ctx)
	if got := tb.discord.take(); len(got) != 0 {
		t.Errorf("announced twice")
	}
}

func TestAnnouncesByDMInUserScope(t *testing.T) {
	tb := newTestBot(t)
	tb.follow(t, dm, frieren.ID, "9")
	tb.anime.airing[frieren.ID] = pick.Airing{Upcoming: []pick.Episode{{Number: 1, AirsAt: start}}}
	tb.refreshStale(ctx)
	tb.announceDue(ctx)

	got := tb.discord.take()
	if len(got) != 1 || got[0].channel != "dm-9" || got[0].msg.Content != "" {
		t.Fatalf("want one DM with no mention text, got %+v", got)
	}
}

func TestDateOnlyEpisodeAnnouncedAtLocalNoon(t *testing.T) {
	tb := newTestBot(t)
	tb.follow(t, guild, severance.ID, "u1")
	tb.store.SetChannel(ctx, guild, "c1")
	tb.store.SetTimezone(ctx, guild, "America/Los_Angeles")
	day := time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC)
	tb.shows.airing[severance.ID] = pick.Airing{Upcoming: []pick.Episode{{Season: 3, Number: 2, AirsAt: day, DateOnly: true}}}
	tb.refreshStale(ctx)

	tb.at(10 * time.Hour) // 19:00 UTC is 11:00 in LA
	tb.announceDue(ctx)
	if got := tb.discord.take(); len(got) != 0 {
		t.Fatalf("too early in LA, sent %d", len(got))
	}
	tb.at(11 * time.Hour) // 20:00 UTC is noon in LA
	tb.announceDue(ctx)
	got := tb.discord.take()
	if len(got) != 1 || !strings.Contains(got[0].msg.Embeds[0].Title, "S3E2 is out today") {
		t.Fatalf("got %+v", got)
	}
}

func TestLateAnnouncementsAreSkipped(t *testing.T) {
	tb := newTestBot(t)
	tb.follow(t, guild, frieren.ID, "u1")
	tb.store.SetChannel(ctx, guild, "c1")
	tb.anime.airing[frieren.ID] = pick.Airing{Upcoming: []pick.Episode{{Number: 7, AirsAt: start.Add(time.Hour)}}}
	tb.refreshStale(ctx)

	tb.at(time.Hour + lateLimit + time.Minute) // the bot was down
	tb.announceDue(ctx)
	if got := tb.discord.take(); len(got) != 0 {
		t.Fatalf("a stale episode shouldn't be announced, sent %d", len(got))
	}
}

func TestEndedTitleIsUnfollowedAfterGrace(t *testing.T) {
	tb := newTestBot(t)
	tb.follow(t, guild, frieren.ID, "u1")
	tb.follow(t, dm, frieren.ID, "9")
	tb.store.SetChannel(ctx, guild, "c1")

	// The finale airs; the next check finds the show finished.
	tb.anime.airing[frieren.ID] = pick.Airing{Upcoming: []pick.Episode{{Number: 28, AirsAt: start.Add(time.Hour)}}}
	tb.refreshStale(ctx)
	tb.at(2 * time.Hour)
	tb.anime.airing[frieren.ID] = pick.Airing{Ended: true}
	if _, err := tb.refresh(ctx, frieren.ID); err != nil {
		t.Fatal(err)
	}
	if f, _ := tb.store.Followed(ctx, guild, ""); len(f) != 1 {
		t.Fatal("still within the grace period, the finale must be announced first")
	}
	tb.announceDue(ctx)
	if got := tb.discord.take(); len(got) != 2 {
		t.Fatalf("finale should go to both scopes, sent %d", len(got))
	}

	tb.at(time.Hour + endGrace + time.Minute)
	tb.refreshStale(ctx)
	if f, _ := tb.store.Followed(ctx, guild, ""); len(f) != 0 {
		t.Errorf("should be unfollowed: %v", f)
	}
	got := tb.discord.take()
	if len(got) != 2 {
		t.Fatalf("both scopes should be told, sent %d", len(got))
	}
	for _, m := range got {
		if !strings.Contains(m.msg.Content, "Frieren** has finished airing") {
			t.Errorf("got %q", m.msg.Content)
		}
	}
}

func TestRefreshStopsWhenRateLimited(t *testing.T) {
	tb := newTestBot(t)
	other := pick.Result{ID: "anilist:1", Kind: pick.Anime, Title: "Cowboy Bebop"}
	tb.store.SaveItem(ctx, other)
	tb.follow(t, guild, frieren.ID, "u1")
	tb.follow(t, guild, other.ID, "u1")
	tb.anime.err = &pick.RateLimitError{Source: "AniList"}
	tb.refreshStale(ctx)
	if tb.anime.calls != 1 {
		t.Errorf("should stop after the first rate limit, made %d calls", tb.anime.calls)
	}
}

func TestPickComponentsFollowRow(t *testing.T) {
	ended := pick.Result{ID: "tmdb:tv:1"}
	if rows := pickComponents(request{}, &ended, false); len(rows) != 1 {
		t.Errorf("no follow row for an ended show: %d rows", len(rows))
	}
	if rows := pickComponents(request{}, nil, false); len(rows) != 1 {
		t.Errorf("no follow row on errors: %d rows", len(rows))
	}
	rows := pickComponents(request{}, &frieren, false)
	if len(rows) != 2 {
		t.Fatalf("want a follow row, got %d rows", len(rows))
	}
	btn := rows[1].(discordgo.ActionsRow).Components[0].(discordgo.Button)
	if btn.CustomID != followPrefix+frieren.ID || len(btn.CustomID) > 100 {
		t.Errorf("follow button ID: %q", btn.CustomID)
	}
}

func TestScheduleEmbed(t *testing.T) {
	now := start
	eps := []storage.Scheduled{
		{Item: frieren, Episode: pick.Episode{Number: 6, AirsAt: now.Add(-time.Hour)}}, // already aired
		{Item: frieren, Episode: pick.Episode{Number: 7, AirsAt: now.Add(24 * time.Hour)}},
		{Item: severance, Episode: pick.Episode{Season: 3, Number: 2, AirsAt: now.Truncate(24 * time.Hour), DateOnly: true}}, // today
	}
	quiet := pick.Result{ID: "anilist:2", Kind: pick.Anime, Title: "Quiet Show"}
	e := scheduleEmbed([]pick.Result{frieren, quiet, severance}, eps, now, time.UTC)

	if strings.Contains(e.Description, "Episode 6") {
		t.Error("aired episodes shouldn't be listed")
	}
	if !strings.Contains(e.Description, "**Frieren** · Episode 7 <t:") || !strings.Contains(e.Description, "**Severance** · S3E2 on <t:") {
		t.Errorf("description: %q", e.Description)
	}
	if len(e.Fields) != 1 || e.Fields[0].Value != "Quiet Show" {
		t.Errorf("quiet titles: %+v", e.Fields)
	}

	if empty := scheduleEmbed(nil, nil, now, time.UTC); !strings.Contains(empty.Description, "Nothing's followed") {
		t.Errorf("empty: %q", empty.Description)
	}
}

func TestEpisodeWhenDateOnlyUsesNoonUTC(t *testing.T) {
	e := pick.Episode{Season: 1, Number: 1, AirsAt: time.Date(2027, 1, 16, 0, 0, 0, 0, time.UTC), DateOnly: true}
	want := time.Date(2027, 1, 16, 12, 0, 0, 0, time.UTC).Unix()
	if got := episodeWhen(e, time.UTC); !strings.Contains(got, "<t:"+strconv.FormatInt(want, 10)+":D>") {
		t.Errorf("got %q", got)
	}
}

func TestZoneChoices(t *testing.T) {
	got := zoneChoices("new york")
	if len(got) != 1 || got[0].Value != "America/New_York" || got[0].Name != "America/New York" {
		t.Errorf("new york: %+v", got)
	}
	if got := zoneChoices("America/Boise"); len(got) == 0 || got[0].Value != "America/Boise" {
		t.Errorf("a valid zone not in the list should be offered: %+v", got)
	}
	if got := zoneChoices(""); len(got) != autocompleteLimit {
		t.Errorf("empty query: %d choices", len(got))
	}
	for _, z := range commonZones {
		if _, err := time.LoadLocation(z); err != nil {
			t.Errorf("bad zone %q: %v", z, err)
		}
	}
}

func TestTitleChoices(t *testing.T) {
	rs := []pick.Result{frieren, severance, frieren}
	got := titleChoices(matching(rs, "  FRI "))
	if len(got) != 1 || got[0].Value != frieren.ID || got[0].Name != "Frieren · Anime · Airing" {
		t.Errorf("got %+v", got)
	}
	if got := titleChoices(matching(rs, "")); len(got) != 2 {
		t.Errorf("duplicates should be dropped: %+v", got)
	}
}

func TestNewCommandsFitDiscordLimits(t *testing.T) {
	b := &Bot{kinds: []pick.Kind{pick.Anime}}
	for _, c := range b.commands() {
		if n := len([]rune(c.Description)); n > 100 {
			t.Errorf("/%s description is %d chars (max 100)", c.Name, n)
		}
		for _, o := range c.Options {
			if n := len([]rune(o.Description)); n > 100 {
				t.Errorf("/%s %s description is %d chars (max 100)", c.Name, o.Name, n)
			}
		}
	}
}

func TestFailingRefreshBacksOff(t *testing.T) {
	tb := newTestBot(t)
	tb.follow(t, guild, frieren.ID, "u1")
	tb.anime.err = errors.New("boom")
	tb.refreshStale(ctx)
	tb.refreshStale(ctx)
	if tb.anime.calls != 1 {
		t.Errorf("a failed title should wait for the next round, made %d calls", tb.anime.calls)
	}
	tb.at(refreshEvery + time.Minute)
	tb.refreshStale(ctx)
	if tb.anime.calls != 2 {
		t.Errorf("should retry next round, made %d calls", tb.anime.calls)
	}
}

func TestDeletedTitleIsTreatedAsEnded(t *testing.T) {
	tb := newTestBot(t)
	tb.follow(t, guild, frieren.ID, "u1")
	tb.store.SetChannel(ctx, guild, "c1")
	tb.anime.err = fmt.Errorf("anilist: %w (404)", pick.ErrNoResults)
	tb.refreshStale(ctx)
	if f, _ := tb.store.Followed(ctx, guild, ""); len(f) != 0 {
		t.Errorf("a deleted title should be unfollowed: %v", f)
	}
}

func TestManyFollowersAreBatched(t *testing.T) {
	tb := newTestBot(t)
	users := make([]string, 120)
	for k := range users {
		users[k] = fmt.Sprintf("%020d", k)
	}
	tb.follow(t, guild, frieren.ID, users...)
	tb.store.SetChannel(ctx, guild, "c1")
	tb.anime.airing[frieren.ID] = pick.Airing{Upcoming: []pick.Episode{{Number: 7, AirsAt: start}}}
	tb.refreshStale(ctx)
	tb.announceDue(ctx)

	got := tb.discord.take()
	if len(got) != 3 {
		t.Fatalf("want 3 messages for 120 followers, got %d", len(got))
	}
	pinged := 0
	for k, m := range got {
		if n := len(m.msg.AllowedMentions.Users); n > 100 {
			t.Errorf("message %d mentions %d users", k, n)
		}
		if n := len(m.msg.Content); n > 2000 {
			t.Errorf("message %d is %d chars", k, n)
		}
		if (len(m.msg.Embeds) > 0) != (k == 0) {
			t.Errorf("only the first message carries the embed")
		}
		pinged += len(m.msg.AllowedMentions.Users)
	}
	if pinged != 120 {
		t.Errorf("pinged %d of 120", pinged)
	}
}

func TestNoAnnouncementForEpisodesBeforeFollowing(t *testing.T) {
	tb := newTestBot(t)
	tb.store.SetChannel(ctx, guild, "c1")
	// The episode aired an hour before the follow (store clock is real time).
	aired := time.Now().Add(-time.Hour)
	*tb.clock = aired.Add(time.Hour + time.Minute)
	tb.follow(t, guild, frieren.ID, "u1")
	tb.anime.airing[frieren.ID] = pick.Airing{Upcoming: []pick.Episode{{Number: 7, AirsAt: aired}}}
	tb.store.SaveAiring(ctx, frieren.ID, tb.anime.airing[frieren.ID], aired.Add(-time.Minute))
	tb.announceDue(ctx)
	if got := tb.discord.take(); len(got) != 0 {
		t.Errorf("shouldn't ping about an episode from before the follow, sent %d", len(got))
	}
}
