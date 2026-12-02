package bot

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/pick"
	"github.com/elliepup/telliebot/internal/storage"
)

func TestMissingPerms(t *testing.T) {
	all := int64(discordgo.PermissionViewChannel | discordgo.PermissionSendMessages | discordgo.PermissionEmbedLinks)
	if got := missingPerms(all); got != nil {
		t.Errorf("all: %v", got)
	}
	if got := missingPerms(discordgo.PermissionAdministrator); got != nil {
		t.Errorf("admin: %v", got)
	}
	if got := missingPerms(discordgo.PermissionViewChannel); !slices.Equal(got, []string{"Send Messages", "Embed Links"}) {
		t.Errorf("view only: %v", got)
	}
	if got := cantPostMessage("c1", []string{"Send Messages", "Embed Links"}); !strings.Contains(got, "**Send Messages**, **Embed Links**") {
		t.Errorf("message: %q", got)
	}
}

func TestChannelFailure(t *testing.T) {
	rest := func(code int) error {
		return &discordgo.RESTError{Message: &discordgo.APIErrorMessage{Code: code}}
	}
	cases := map[error]string{
		rest(discordgo.ErrCodeUnknownChannel):     storage.ChannelDeleted,
		rest(discordgo.ErrCodeMissingAccess):      storage.ChannelNoAccess,
		rest(discordgo.ErrCodeMissingPermissions): storage.ChannelPermissions,
	}
	for err, want := range cases {
		if got, ok := channelFailure(err); !ok || got != want {
			t.Errorf("%v: got %q", err, got)
		}
	}
	for _, err := range []error{nil, errors.New("timeout"), rest(50007), &discordgo.RESTError{}} {
		if _, ok := channelFailure(err); ok {
			t.Errorf("%v shouldn't count as a broken channel", err)
		}
	}
}

func TestBrokenChannelFallsBackToDMs(t *testing.T) {
	tb := newTestBot(t)
	tb.store.SetChannel(ctx, guild, "c1")
	tb.follow(t, guild, frieren.ID, "u1", "u2", "u3")
	tb.store.SetNotifyMode(ctx, "u3", guild, storage.NotifyBoth)
	tb.discord.broken = map[string]int{"c1": discordgo.ErrCodeMissingPermissions}

	got := tb.airNow(t)
	var dms []string
	for _, m := range got {
		dms = append(dms, strings.TrimPrefix(m.channel, "dm-"))
		if len(m.msg.Embeds) != 1 {
			t.Errorf("DM without the card: %+v", m.msg)
		}
	}
	// u3 already had a DM, so isn't sent a second.
	if !slices.Equal(dms, []string{"u3", "u1", "u2"}) {
		t.Errorf("DMs: %v", dms)
	}
	st, _ := tb.store.Settings(ctx, guild)
	if st.ChannelError != storage.ChannelPermissions || st.ChannelErrorAt.IsZero() {
		t.Errorf("failure not recorded: %+v", st)
	}

	// The next episode skips the channel and goes straight to DMs.
	tb.at(time.Hour)
	tb.anime.airing[frieren.ID] = pick.Airing{Upcoming: []pick.Episode{{Number: 8, AirsAt: start.Add(time.Hour)}}}
	tb.store.SaveAiring(ctx, frieren.ID, tb.anime.airing[frieren.ID], tb.now())
	tb.announceDue(ctx)
	got = tb.discord.take()
	if len(got) != 3 {
		t.Fatalf("want 3 DMs, got %+v", got)
	}
	for _, m := range got {
		if !strings.HasPrefix(m.channel, "dm-") {
			t.Errorf("posted in %s while the channel is broken", m.channel)
		}
	}
}

// More followers than fit in one message: everyone in every batch gets a DM.
func TestBrokenChannelDMsEveryBatch(t *testing.T) {
	tb := newTestBot(t)
	tb.store.SetChannel(ctx, guild, "c1")
	users := make([]string, mentionBatch+5)
	for k := range users {
		users[k] = fmt.Sprintf("u%d", k)
	}
	tb.follow(t, guild, frieren.ID, users...)
	tb.discord.broken = map[string]int{"c1": discordgo.ErrCodeUnknownChannel}
	got := tb.airNow(t)
	if len(got) != len(users) {
		t.Errorf("every follower should get a DM, got %d of %d", len(got), len(users))
	}
}

func TestTransientChannelErrorIsNotRecorded(t *testing.T) {
	tb := newTestBot(t)
	tb.store.SetChannel(ctx, guild, "c1")
	tb.follow(t, guild, frieren.ID, "u1")
	tb.discord.down = true
	tb.airNow(t)
	if st, _ := tb.store.Settings(ctx, guild); st.ChannelError != "" {
		t.Errorf("a network error isn't a broken channel: %+v", st)
	}
}

func TestWorkingPostClearsFailure(t *testing.T) {
	tb := newTestBot(t)
	tb.store.SetChannel(ctx, guild, "c1")
	tb.store.MarkChannelFailed(ctx, guild, "c1", storage.ChannelPermissions, start)
	// Someone fixed the permissions and picked the channel again.
	tb.store.SetChannel(ctx, guild, "c1")
	tb.follow(t, guild, frieren.ID, "u1")
	got := tb.airNow(t)
	if len(got) != 1 || got[0].channel != "c1" {
		t.Errorf("got %+v", got)
	}
	if st, _ := tb.store.Settings(ctx, guild); st.ChannelError != "" {
		t.Errorf("should be clear: %+v", st)
	}
}

func TestSettingsEmbedShowsChannelProblem(t *testing.T) {
	at := time.Unix(1_800_000_000, 0)
	for reason, want := range map[string]string{
		storage.ChannelDeleted:     "was deleted on <t:1800000000:D>",
		storage.ChannelNoAccess:    "couldn't see <#c1>",
		storage.ChannelPermissions: "couldn't post in <#c1> on <t:1800000000:D>",
	} {
		st := storage.Settings{ChannelID: "c1", ChannelError: reason, ChannelErrorAt: at}
		e := settingsEmbed(st, true, []string{"a note"})
		if e.Color != colorWarn || !strings.HasPrefix(e.Description, "⚠️") || !strings.Contains(e.Description, want) || !strings.HasSuffix(e.Description, "a note") {
			t.Errorf("%s: %q", reason, e.Description)
		}
		if !strings.Contains(embedText(e), "Channel: <#c1> (not working)") {
			t.Errorf("%s: %q", reason, embedText(e))
		}
		if strings.Contains(embedText(channelWarning(st)), "<@") {
			t.Errorf("%s: the public warning mustn't mention anyone", reason)
		}
	}
	if e := settingsEmbed(storage.Settings{ChannelID: "c1"}, true, nil); e.Color != colorInfo || strings.Contains(e.Description, "⚠️") {
		t.Errorf("working: %+v", e)
	}
}

func TestFollowDefaultsChannelOnlyWhereItCanPost(t *testing.T) {
	tb := newTestBot(t)
	tb.store.SaveAiring(ctx, frieren.ID, pick.Airing{}, start)
	in := func(perms int64) *discordgo.InteractionCreate {
		return &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
			GuildID: "1", ChannelID: "c9", AppPermissions: perms,
			Member: &discordgo.Member{User: &discordgo.User{ID: "u1"}},
		}}
	}
	tb.Bot.follow(ctx, in(discordgo.PermissionViewChannel), list{Scope: guild}, frieren.ID)
	if st, _ := tb.store.Settings(ctx, guild); st.ChannelID != "" {
		t.Errorf("can't post in c9, so it shouldn't be the channel: %+v", st)
	}
	tb.Bot.follow(ctx, in(discordgo.PermissionViewChannel|discordgo.PermissionSendMessages|discordgo.PermissionEmbedLinks), list{Scope: guild}, frieren.ID)
	if st, _ := tb.store.Settings(ctx, guild); st.ChannelID != "c9" {
		t.Errorf("want c9: %+v", st)
	}
}
