package bot

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/pick"
	"github.com/elliepup/telliebot/internal/storage"
)

func TestDelivery(t *testing.T) {
	p := func(mode string, failed bool) storage.NotifyPref {
		return storage.NotifyPref{Mode: mode, DMFailed: failed}
	}
	cases := []struct {
		name        string
		scope       string
		pref        storage.NotifyPref
		channel     bool
		dm, mention bool
	}{
		{"server default", guild, p("", false), true, false, true},
		{"server channel", guild, p(storage.NotifyChannel, false), true, false, true},
		{"server DM", guild, p(storage.NotifyDM, false), true, true, false},
		{"server both", guild, p(storage.NotifyBoth, false), true, true, true},
		{"failed DMs fall back to the channel", guild, p(storage.NotifyDM, true), true, false, true},
		{"failed both is channel only", guild, p(storage.NotifyBoth, true), true, false, true},
		{"no channel means DM", guild, p("", false), false, true, false},
		{"no channel, failed DMs: still try", guild, p(storage.NotifyDM, true), false, true, false},
		{"group", "group:1", p("", false), false, true, false},
		{"group, failed", "group:1", p(storage.NotifyDM, true), false, true, false},
		{"group with a channel defaults to DM", "group:1", p("", false), true, true, false},
		{"group channel", "group:1", p(storage.NotifyChannel, false), true, false, true},
		{"group both", "group:1", p(storage.NotifyBoth, false), true, true, true},
		{"group, failed DMs, with a channel", "group:1", p("", true), true, false, true},
		{"group channel, but none set", "group:1", p(storage.NotifyChannel, false), false, true, false},
		{"own list", dm, p(storage.NotifyChannel, false), true, true, false},
	}
	for _, c := range cases {
		dm, mention := delivery(c.scope, c.pref, c.channel)
		if dm != c.dm || mention != c.mention {
			t.Errorf("%s: got dm=%v mention=%v", c.name, dm, mention)
		}
	}
}

func TestCannotDM(t *testing.T) {
	if cannotDM(errors.New("boom")) || cannotDM(nil) || cannotDM(&discordgo.RESTError{}) {
		t.Error("only error 50007 counts")
	}
	if !cannotDM(errors.Join(errors.New("send"), &discordgo.RESTError{Message: &discordgo.APIErrorMessage{Code: 50007}})) {
		t.Error("wrapped 50007")
	}
}

// airNow schedules Frieren episode 7 now and announces what's due.
func (tb *testBot) airNow(t *testing.T) []sent {
	t.Helper()
	tb.anime.airing[frieren.ID] = pick.Airing{Upcoming: []pick.Episode{{Number: 7, AirsAt: start}}}
	tb.refreshStale(ctx)
	tb.announceDue(ctx)
	return tb.discord.take()
}

func TestAnnounceSplitsDMsAndMentions(t *testing.T) {
	tb := newTestBot(t)
	tb.store.SetChannel(ctx, guild, "c1")
	tb.follow(t, guild, frieren.ID, "u1", "u2", "u3", "u4")
	tb.store.SetNotifyMode(ctx, "u2", guild, storage.NotifyDM)
	tb.store.SetNotifyMode(ctx, "u3", guild, storage.NotifyBoth)
	tb.store.SetNotifyMode(ctx, "u4", guild, storage.NotifyDM)
	tb.discord.closed = map[string]bool{"u4": true}

	got := tb.airNow(t)
	var dms []string
	var channel []sent
	for _, m := range got {
		if u, ok := strings.CutPrefix(m.channel, "dm-"); ok {
			dms = append(dms, u)
			if m.msg.Content != "📺 a server" || len(m.msg.Embeds) != 1 || len(m.msg.AllowedMentions.Users) != 0 {
				t.Errorf("DM: %+v", m.msg)
			}
			continue
		}
		channel = append(channel, m)
	}
	if !slices.Equal(dms, []string{"u2", "u3"}) {
		t.Errorf("DMs went to %v", dms)
	}
	// u4's DM failed, so they're pinged in the channel instead.
	if len(channel) != 1 || channel[0].channel != "c1" || channel[0].msg.Content != "<@u1> <@u3> <@u4>" ||
		!slices.Equal(channel[0].msg.AllowedMentions.Users, []string{"u1", "u3", "u4"}) || len(channel[0].msg.Embeds) != 1 {
		t.Errorf("channel: %+v", channel)
	}

	if p, _ := tb.store.NotifyPref(ctx, "u4", guild); !p.DMFailed {
		t.Error("u4's failure should be recorded")
	}
	// Next time, u4 goes straight to the channel.
	tb.at(time.Hour)
	tb.anime.airing[frieren.ID] = pick.Airing{Upcoming: []pick.Episode{{Number: 8, AirsAt: start.Add(time.Hour)}}}
	tb.store.SaveAiring(ctx, frieren.ID, tb.anime.airing[frieren.ID], tb.now())
	tb.announceDue(ctx)
	pinged := false
	for _, m := range tb.discord.take() {
		if m.channel == "c1" {
			pinged = strings.Contains(m.msg.Content, "<@u4>")
		}
	}
	if !pinged {
		t.Error("u4 should be mentioned in the channel for episode 8")
	}
}

func TestAnnounceTransientDMFailureIsNotRecorded(t *testing.T) {
	tb := newTestBot(t)
	tb.store.SetChannel(ctx, guild, "c1")
	tb.follow(t, guild, frieren.ID, "u1")
	tb.store.SetNotifyMode(ctx, "u1", guild, storage.NotifyDM)
	tb.discord.down = true
	tb.airNow(t)
	if p, _ := tb.store.NotifyPref(ctx, "u1", guild); p.DMFailed {
		t.Error("a network error isn't the person's DMs being closed")
	}
}

func TestAnnounceWithNoChannelSendsDMs(t *testing.T) {
	tb := newTestBot(t)
	tb.follow(t, guild, frieren.ID, "u1", "u2")
	got := tb.airNow(t)
	if len(got) != 2 || got[0].channel != "dm-u1" || got[1].channel != "dm-u2" {
		t.Errorf("want a DM each, got %+v", got)
	}
}

func TestGroupDMFailureIsRecorded(t *testing.T) {
	tb := newTestBot(t)
	id := familyWithSam(t, tb)
	scope := storage.GroupScope(id)
	tb.follow(t, scope, frieren.ID, nick.ID, sam.ID)
	tb.discord.closed = map[string]bool{sam.ID: true}
	got := tb.airNow(t)
	if len(got) != 1 || got[0].channel != "dm-"+nick.ID {
		t.Errorf("got %+v", got)
	}

	notice := tb.dmFailureNotice(ctx, sam.ID)
	if notice == nil || !strings.Contains(notice.Description, "**Family** stopped working, so you'll miss alerts") {
		t.Fatalf("notice: %+v", notice)
	}
	if tb.dmFailureNotice(ctx, sam.ID) != nil {
		t.Error("told twice")
	}
	if tb.dmFailureNotice(ctx, nick.ID) != nil {
		t.Error("Nick's DMs work")
	}
}

func TestDMFailureNoticeNamesTheChannel(t *testing.T) {
	tb := newTestBot(t)
	tb.store.SetChannel(ctx, guild, "c1")
	tb.store.MarkDMFailed(ctx, "u1", guild)
	e := tb.dmFailureNotice(ctx, "u1")
	if e == nil || !strings.Contains(e.Description, "pinged in <#c1> instead") || e.Color != colorWarn {
		t.Errorf("got %+v", e)
	}
}

func TestSetNotify(t *testing.T) {
	tb := newTestBot(t)
	server := list{Scope: guild}
	tb.store.SetChannel(ctx, guild, "c1")

	// Switching to DMs sends a test DM first.
	e, ok := tb.setNotify(ctx, "u1", server, storage.NotifyDM)
	if !ok || !strings.Contains(e.Description, "By DM") {
		t.Errorf("DM: %+v", e)
	}
	if got := tb.discord.take(); len(got) != 1 || got[0].channel != "dm-u1" || !strings.Contains(embedText(got[0].msg.Embeds[0]), "You'll get new-episode alerts") {
		t.Errorf("test DM: %+v", got)
	}
	if p, _ := tb.store.NotifyPref(ctx, "u1", guild); p.Mode != storage.NotifyDM {
		t.Errorf("saved: %+v", p)
	}

	// Channel needs no test DM.
	if e, ok := tb.setNotify(ctx, "u1", server, storage.NotifyChannel); !ok || !strings.Contains(e.Description, "Pinged in <#c1>") {
		t.Errorf("channel: %+v", e)
	}
	if got := tb.discord.take(); len(got) != 0 {
		t.Errorf("no DM for channel: %+v", got)
	}

	// Closed DMs: nothing changes, and they're told how to fix it.
	tb.discord.closed = map[string]bool{"u1": true}
	e, ok = tb.setNotify(ctx, "u1", server, storage.NotifyBoth)
	if ok || !strings.Contains(e.Description, "Allow direct messages from server members") || !strings.Contains(e.Description, "wasn't changed") {
		t.Errorf("closed: %+v", e)
	}
	if p, _ := tb.store.NotifyPref(ctx, "u1", guild); p.Mode != storage.NotifyChannel {
		t.Errorf("should still be channel: %+v", p)
	}

	// Choosing again clears a recorded failure.
	tb.discord.closed = nil
	tb.store.MarkDMFailed(ctx, "u1", guild)
	if _, ok := tb.setNotify(ctx, "u1", server, storage.NotifyDM); !ok {
		t.Fatal("DM again")
	}
	if p, _ := tb.store.NotifyPref(ctx, "u1", guild); p.DMFailed {
		t.Error("failure should be cleared")
	}

	group := list{Scope: "group:1", Token: "g1", Name: "Family"}
	if e, ok := tb.setNotify(ctx, "u1", group, storage.NotifyChannel); ok || !strings.Contains(e.Description, "doesn't have a channel") {
		t.Errorf("group channel: %+v", e)
	}
	if e, ok := tb.setNotify(ctx, "u1", list{Scope: dm}, storage.NotifyChannel); ok || !strings.Contains(e.Description, "always come by DM") {
		t.Errorf("own list: %+v", e)
	}
}

func TestFollowOffersDMs(t *testing.T) {
	tb := newTestBot(t)
	tb.store.SetChannel(ctx, guild, "c1")
	tb.store.SaveAiring(ctx, frieren.ID, pick.Airing{}, start) // fresh: no lookup needed
	i := &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{GuildID: "1", ChannelID: "c1", Member: &discordgo.Member{User: &discordgo.User{ID: "u1"}}}}

	e, comps := tb.Bot.follow(ctx, i, list{Scope: guild}, frieren.ID)
	if !strings.Contains(embedText(e), "Pings: Pinged in <#c1>") {
		t.Errorf("card: %q", embedText(e))
	}
	ids := buttonIDs(groupReply{Components: comps})
	if !slices.Contains(ids, dmMeID) {
		t.Errorf("want a DM me button: %v", ids)
	}
	if left := buttonIDs(groupReply{Components: withoutButton(comps, dmMeID)}); slices.Contains(left, dmMeID) || len(left) != 1 {
		t.Errorf("after removing: %v", left)
	}

	tb.store.SetNotifyMode(ctx, "u1", guild, storage.NotifyDM)
	e, comps = tb.Bot.follow(ctx, i, list{Scope: guild}, frieren.ID)
	if ids := buttonIDs(groupReply{Components: comps}); slices.Contains(ids, dmMeID) || !strings.Contains(embedText(e), "Pings: By DM") {
		t.Errorf("already DMs: %v %q", ids, embedText(e))
	}
}
