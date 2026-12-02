package bot

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/pick"
	"github.com/elliepup/telliebot/internal/storage"
)

// familyWithChannel makes Nick's group with Sam and Eve in it, and gives it
// channel c5 in server g5.
func familyWithChannel(t *testing.T, tb *testBot) (gid string, scope string) {
	t.Helper()
	gid = family(t, tb)
	joinViaButton(t, tb, nick, sam, gid)
	joinViaButton(t, tb, nick, eve, gid)
	mustContain(t, tb.groupCommand(ctx, nick, cmd("settings", "channel", "c5", "guild", "g5")), "Channel: <#c5>")
	id, _ := strconv.ParseInt(gid, 10, 64)
	return gid, storage.GroupScope(id)
}

func TestGroupSettingsChannel(t *testing.T) {
	tb := newTestBot(t)
	gid, scope := familyWithChannel(t, tb)

	r := tb.groupCommand(ctx, nick, cmd("settings"))
	mustContain(t, r, "Pings: By DM, or in the channel for members who choose it")
	if st, _ := tb.store.Settings(ctx, scope); st.ChannelGuild != "g5" {
		t.Errorf("the channel's server should be saved: %+v", st)
	}

	mustContain(t, tb.groupCommand(ctx, sam, cmd("settings", "channel", "c6", "guild", "g5")), "Only admins")
	mustContain(t, tb.groupCommand(ctx, nick, cmd("settings", "channel", "c6")), "from the server it's in")
	mustContain(t, tb.groupCommand(ctx, nick, cmd("settings", "channel", "c6", "no_channel", "true", "guild", "g5")), "not both")
	// A mistake changes nothing, not even the time zone given with it.
	tb.groupCommand(ctx, nick, cmd("settings", "timezone", "Europe/Berlin", "channel", "c6", "no_channel", "true", "guild", "g5"))
	if st, _ := tb.store.Settings(ctx, scope); st.Timezone != "" || st.ChannelID != "c5" {
		t.Errorf("changed after a mistake: %+v", st)
	}

	mustContain(t, tb.groupCommand(ctx, nick, cmd("settings", "no_channel", "true", "group", gid)), "Channel: None: alerts come by DM")
	if st, _ := tb.store.Settings(ctx, scope); st.ChannelID != "" || st.ChannelGuild != "" {
		t.Errorf("cleared: %+v", st)
	}
	// no_channel:false changes nothing.
	tb.groupCommand(ctx, nick, cmd("settings", "channel", "c5", "guild", "g5"))
	tb.groupCommand(ctx, nick, cmd("settings", "no_channel", "false"))
	if st, _ := tb.store.Settings(ctx, scope); st.ChannelID != "c5" {
		t.Errorf("no_channel:false cleared it: %+v", st)
	}
}

func TestGroupSettingsShowsBrokenChannel(t *testing.T) {
	tb := newTestBot(t)
	_, scope := familyWithChannel(t, tb)
	tb.store.MarkChannelFailed(ctx, scope, "c5", storage.ChannelPermissions, start)
	r := tb.groupCommand(ctx, nick, cmd("settings"))
	if r.Embed.Color != colorWarn || !strings.HasPrefix(r.Embed.Description, "⚠️ I couldn't post in <#c5>") {
		t.Errorf("got %+v", r.Embed)
	}
	mustContain(t, r, "Channel: <#c5> (not working)")
}

func TestGroupAlertsInChannel(t *testing.T) {
	tb := newTestBot(t)
	_, scope := familyWithChannel(t, tb)
	tb.follow(t, scope, frieren.ID, nick.ID, sam.ID, eve.ID)
	tb.store.SetNotifyMode(ctx, nick.ID, scope, storage.NotifyChannel)
	tb.store.SetNotifyMode(ctx, sam.ID, scope, storage.NotifyBoth)
	// Eve keeps the group default, DM.
	got := tb.airNow(t)

	var channel []sent
	var dms []string
	for _, m := range got {
		if m.channel == "c5" {
			channel = append(channel, m)
		} else {
			dms = append(dms, strings.TrimPrefix(m.channel, "dm-"))
		}
	}
	if !slices.Equal(dms, []string{sam.ID, eve.ID}) {
		t.Errorf("DMs: %v", dms)
	}
	if len(channel) != 1 {
		t.Fatalf("want one channel message, got %+v", channel)
	}
	m := channel[0].msg
	if m.Content != "👥 **Family** <@100> <@200>" || !slices.Equal(m.AllowedMentions.Users, []string{nick.ID, sam.ID}) || len(m.Embeds) != 1 {
		t.Errorf("channel message: %q %+v", m.Content, m.AllowedMentions)
	}
}

func TestGroupMembersOutsideTheServerGetDMs(t *testing.T) {
	tb := newTestBot(t)
	_, scope := familyWithChannel(t, tb)
	tb.follow(t, scope, frieren.ID, nick.ID, sam.ID)
	tb.store.SetNotifyMode(ctx, nick.ID, scope, storage.NotifyChannel)
	tb.store.SetNotifyMode(ctx, sam.ID, scope, storage.NotifyChannel)
	tb.discord.members = map[string][]string{"g5": {nick.ID}} // Sam's not in g5

	got := tb.airNow(t)
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	for _, m := range got {
		switch m.channel {
		case "c5":
			if m.msg.Content != "👥 **Family** <@100>" {
				t.Errorf("channel: %q", m.msg.Content)
			}
		case "dm-" + sam.ID:
		default:
			t.Errorf("unexpected message to %s", m.channel)
		}
	}
}

func TestBrokenGroupChannelFallsBackToDMs(t *testing.T) {
	tb := newTestBot(t)
	_, scope := familyWithChannel(t, tb)
	tb.follow(t, scope, frieren.ID, nick.ID)
	tb.store.SetNotifyMode(ctx, nick.ID, scope, storage.NotifyChannel)
	tb.discord.broken = map[string]int{"c5": discordgo.ErrCodeMissingAccess}

	got := tb.airNow(t)
	if len(got) != 1 || got[0].channel != "dm-"+nick.ID || got[0].msg.Content != "👥 **Family**" {
		t.Errorf("got %+v", got)
	}
	if st, _ := tb.store.Settings(ctx, scope); st.ChannelError != storage.ChannelNoAccess {
		t.Errorf("failure not recorded: %+v", st)
	}
}

func TestNotifyMeInAGroupWithAChannel(t *testing.T) {
	tb := newTestBot(t)
	gid, scope := familyWithChannel(t, tb)
	id, _ := strconv.ParseInt(gid, 10, 64)
	l := list{Scope: scope, Token: groupToken(id), Name: "Family"}

	e, ok := tb.setNotify(ctx, sam.ID, l, storage.NotifyChannel)
	if !ok || !strings.Contains(e.Description, "Pinged in <#c5>") {
		t.Errorf("channel: %+v", e)
	}
	tb.discord.members = map[string][]string{"g5": {sam.ID}}
	e, ok = tb.setNotify(ctx, eve.ID, l, storage.NotifyBoth)
	if ok || !strings.Contains(e.Description, "in a server you're not in") {
		t.Errorf("Eve isn't in g5: %+v", e)
	}
	if p, _ := tb.store.NotifyPref(ctx, eve.ID, scope); p.Mode != storage.NotifyDefault {
		t.Errorf("Eve's setting changed: %+v", p)
	}

	// The follow card says where Sam's pings go, with no server-only button.
	i := &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{GuildID: "g9", ChannelID: "c9", Member: &discordgo.Member{User: &discordgo.User{ID: sam.ID}}}}
	tb.store.SaveAiring(ctx, frieren.ID, pick.Airing{}, start)
	e, comps := tb.Bot.follow(ctx, i, l, frieren.ID)
	if !strings.Contains(embedText(e), "Pings: Pinged in <#c5>") || slices.Contains(buttonIDs(groupReply{Components: comps}), dmMeID) {
		t.Errorf("follow card: %q", embedText(e))
	}
	// Following in a group never makes this server's channel the default.
	if st, _ := tb.store.Settings(ctx, "guild:g9"); st.ChannelID != "" {
		t.Errorf("server channel set from a group follow: %+v", st)
	}
}
