package bot

import (
	"strconv"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/pick"
	"github.com/elliepup/telliebot/internal/storage"
)

// inGuild is an interaction from user u in server 1.
func inGuild(u actor) *discordgo.InteractionCreate {
	return &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{
		GuildID: "1",
		Member:  &discordgo.Member{User: &discordgo.User{ID: u.ID}},
	}}
}

// familyWithSam makes Nick's Family group with Sam in it, and returns its ID.
func familyWithSam(t *testing.T, tb *testBot) int64 {
	t.Helper()
	gid := family(t, tb)
	joinViaButton(t, tb, nick, sam, gid)
	id, _ := strconv.ParseInt(gid, 10, 64)
	return id
}

func TestListTokens(t *testing.T) {
	cases := []struct{ prefix, tok, rest string }{
		{seenPrefix, "", "tmdb:movie:603"},
		{seenPrefix, "g7", "tmdb:movie:603"},
		{savePrefix, "g12", "anilist:21"},
		{unseenPrefix, "g3", "w:anilist:21"},
		{wlRemoveID, "g3", ""},
		{wlRemoveID, "", "anime"},
	}
	for _, c := range cases {
		id := withList(c.prefix, c.tok, c.rest)
		tok, rest := splitList(strings.TrimPrefix(id, c.prefix))
		if tok != c.tok || rest != c.rest {
			t.Errorf("%q: got %q %q", id, tok, rest)
		}
	}
	// Buttons from before groups have no token.
	if tok, rest := splitList("tmdb:tv:1"); tok != "" || rest != "tmdb:tv:1" {
		t.Errorf("old ID: %q %q", tok, rest)
	}
	for _, bad := range []string{"g:x", "gx:1", "g0:1", "g-1:1"} {
		if tok, _ := splitList(bad); tok != "" {
			t.Errorf("%q isn't a token, got %q", bad, tok)
		}
	}
}

func TestRerollKeepsList(t *testing.T) {
	req := request{Mood: "cozy", Kind: "anime", Rating: "8", Length: "short", Era: "2010s", From: fromWatchlist, List: "g42"}
	got, ok := parseCustomID(req.customID())
	if !ok || got != req {
		t.Errorf("got %+v", got)
	}
	req.List = ""
	if !strings.HasSuffix(req.customID(), ":watchlist") {
		t.Errorf("no list should keep the old 7-part form: %q", req.customID())
	}

	// The longest possible ID still fits Discord's limit.
	longest := request{Mood: "mindbending", Kind: "movie", Rating: "8.5", Length: "medium", Era: "2020s", From: fromWatchlist, List: groupToken(9223372036854775807)}
	if n := len(longest.customID()); n > 100 {
		t.Errorf("custom ID is %d chars", n)
	}
	if n := len(withList(unseenPrefix, longest.List, "w:tmdb:movie:1234567890")); n > 100 {
		t.Errorf("undo ID is %d chars", n)
	}
}

func TestButtonsCarryList(t *testing.T) {
	res := pick.Result{ID: "tmdb:tv:1", Ongoing: true, TrailerURL: "https://youtube.com/x"}
	rows := pickComponents(request{List: "g7"}, &res, false)
	var ids []string
	for _, row := range rows {
		for _, c := range row.(discordgo.ActionsRow).Components {
			if b := c.(discordgo.Button); b.CustomID != "" {
				ids = append(ids, b.CustomID)
			}
		}
	}
	want := []string{"reroll:::::::g7", "seen:g7:tmdb:tv:1", "save:g7:tmdb:tv:1", "more:g7:tmdb:tv:1", "follow:g7:tmdb:tv:1"}
	if strings.Join(ids, " ") != strings.Join(want, " ") {
		t.Errorf("got  %v\nwant %v", ids, want)
	}

	flip := markSaved("g7", "tmdb:tv:1")
	if b := flip(discordgo.Button{Label: "Save", CustomID: "save:g7:tmdb:tv:1"}); !b.Disabled {
		t.Error("should mark the group's Save button")
	}
	if b := flip(discordgo.Button{Label: "Save", CustomID: "save:tmdb:tv:1"}); b.Disabled {
		t.Error("shouldn't touch another list's button")
	}
}

func TestResolveList(t *testing.T) {
	tb := newTestBot(t)
	id := familyWithSam(t, tb)
	gid := strconv.FormatInt(id, 10)
	i := inGuild(sam)

	l, deny := tb.resolveList(ctx, i, "")
	if deny != "" || l.Scope != "guild:1" || l.isGroup() {
		t.Errorf("no active list: %+v %q", l, deny)
	}
	l, _ = tb.resolveList(ctx, i, gid)
	if l.Scope != "group:"+gid || l.Token != "g"+gid || l.Name != "Family" {
		t.Errorf("by ID: %+v", l)
	}
	if l, _ := tb.resolveList(ctx, i, "family"); l.Name != "Family" {
		t.Errorf("by name: %+v", l)
	}
	if _, deny := tb.resolveList(ctx, inGuild(eve), gid); deny == "" {
		t.Error("Eve isn't in Family")
	}

	mustContain(t, tb.groupCommand(ctx, sam, cmd("use", "group", gid)), "Now using Family")
	if l, _ := tb.resolveList(ctx, i, ""); l.Name != "Family" {
		t.Errorf("active list: %+v", l)
	}
	if l, _ := tb.resolveList(ctx, i, defaultListValue); l.Scope != "guild:1" {
		t.Errorf("list: default overrides the active list: %+v", l)
	}

	// Kicked: the next command falls back and says so, once.
	tb.store.SetActiveList(ctx, sam.ID, "group:"+gid) // as if it hadn't been reset
	tb.store.RemoveMember(ctx, id, sam.ID, sam.ID)
	tb.store.SetActiveList(ctx, sam.ID, "group:"+gid)
	l, deny = tb.resolveList(ctx, i, "")
	if deny != "" || l.Scope != "guild:1" || !strings.Contains(l.Note, "back on the server's list") {
		t.Errorf("stale active list: %+v %q", l, deny)
	}
	if l, _ := tb.resolveList(ctx, i, ""); l.Note != "" {
		t.Errorf("the note should only show once: %q", l.Note)
	}
}

func TestClickList(t *testing.T) {
	tb := newTestBot(t)
	id := familyWithSam(t, tb)
	tok := groupToken(id)

	if l, deny := tb.clickList(ctx, inGuild(sam), tok); deny != "" || l.Scope != storage.GroupScope(id) {
		t.Errorf("member: %+v %q", l, deny)
	}
	if _, deny := tb.clickList(ctx, inGuild(eve), tok); !strings.Contains(deny, "This is **Family**'s list") {
		t.Errorf("non-member: %q", deny)
	}
	if l, deny := tb.clickList(ctx, inGuild(eve), ""); deny != "" || l.Scope != "guild:1" {
		t.Errorf("default list: %+v %q", l, deny)
	}
	tb.store.DeleteGroup(ctx, id, nick.ID)
	if _, deny := tb.clickList(ctx, inGuild(sam), tok); !strings.Contains(deny, "no longer exists") {
		t.Errorf("deleted group: %q", deny)
	}
}

func TestGroupUseDefault(t *testing.T) {
	tb := newTestBot(t)
	gid := family(t, tb)
	tb.groupCommand(ctx, nick, cmd("use", "group", gid))
	mustContain(t, tb.groupCommand(ctx, nick, cmd("use", "group", defaultListValue)), "Back to the list where you are")
	if got, _ := tb.store.ActiveList(ctx, nick.ID); got != "" {
		t.Errorf("active list: %q", got)
	}
	// Anyone can go back to the default, even without groups.
	mustContain(t, tb.groupCommand(ctx, eve, cmd("use", "group", defaultListValue)), "Back to the list")
	mustContain(t, tb.groupCommand(ctx, eve, cmd("use", "group", gid)), "not in any groups")
}

func TestGroupSettingsTimezone(t *testing.T) {
	tb := newTestBot(t)
	id := familyWithSam(t, tb)

	mustContain(t, tb.groupCommand(ctx, sam, cmd("settings", "timezone", "Europe/Berlin")), "Only admins")
	mustContain(t, tb.groupCommand(ctx, nick, cmd("settings", "timezone", "Mars/Olympus", "invites", storage.InvitesAnyone)), "nothing was changed")
	if g, _ := tb.store.Group(ctx, id); g.Invites != storage.InvitesAdmins {
		t.Error("a bad time zone shouldn't save the other settings")
	}
	mustContain(t, tb.groupCommand(ctx, nick, cmd("settings", "timezone", "Europe/Berlin")), "Time zone: Europe/Berlin")
	if st, _ := tb.store.Settings(ctx, storage.GroupScope(id)); st.Timezone != "Europe/Berlin" {
		t.Errorf("saved: %+v", st)
	}
	mustContain(t, tb.groupCommand(ctx, nick, cmd("settings", "timezone", "utc")), "Time zone: UTC")
}

func TestGroupAnnouncementsGoByDM(t *testing.T) {
	tb := newTestBot(t)
	id := familyWithSam(t, tb)
	scope := storage.GroupScope(id)
	tb.follow(t, scope, frieren.ID, nick.ID, sam.ID)
	tb.anime.airing[frieren.ID] = pick.Airing{Upcoming: []pick.Episode{{Number: 7, AirsAt: start}}}
	tb.refreshStale(ctx)
	tb.announceDue(ctx)

	got := tb.discord.take()
	if len(got) != 2 || got[0].channel != "dm-"+nick.ID || got[1].channel != "dm-"+sam.ID {
		t.Fatalf("want a DM to each follower, got %+v", got)
	}
	for _, m := range got {
		if m.msg.Content != "👥 **Family**" || len(m.msg.Embeds) != 1 || len(m.msg.AllowedMentions.Users) != 0 {
			t.Errorf("DM: %+v", m.msg)
		}
	}

	// When the show ends, each follower hears about it.
	tb.at(endGrace + 2*refreshEvery)
	tb.anime.airing[frieren.ID] = pick.Airing{Ended: true}
	tb.refreshStale(ctx)
	got = tb.discord.take()
	if len(got) != 2 || !strings.Contains(got[0].msg.Content, "no longer followed in **Family**") {
		t.Errorf("ended: %+v", got)
	}
}

func TestListChoices(t *testing.T) {
	tb := newTestBot(t)
	family(t, tb)
	got := tb.listChoices(ctx, inGuild(nick), "")
	if len(got) != 2 || got[0].Value != defaultListValue || got[0].Name != "This server's list" || got[1].Name != "Family · owner · 1 member" {
		t.Errorf("got %+v", got)
	}
	dm := &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{User: &discordgo.User{ID: nick.ID}}}
	if got := tb.listChoices(ctx, dm, "fam"); len(got) != 1 || got[0].Name != "Family · owner · 1 member" {
		t.Errorf("filtered: %+v", got)
	}
	if got := tb.listChoices(ctx, dm, "own"); len(got) != 1 || got[0].Name != "Your own list" {
		t.Errorf("DMs: %+v", got)
	}
}

func TestGroupLabels(t *testing.T) {
	l := list{Scope: "group:7", Token: "g7", Name: "Family"}
	e := labelEmbed(&discordgo.MessageEmbed{Footer: &discordgo.MessageEmbedFooter{Text: "😌 Cozy · Anime"}}, l)
	if e.Footer.Text != "👥 Family · 😌 Cozy · Anime" {
		t.Errorf("footer: %q", e.Footer.Text)
	}
	if e := labelEmbed(&discordgo.MessageEmbed{}, list{Scope: "guild:1"}); e.Footer != nil {
		t.Error("the default list has no label")
	}
	embed, comps := watchlistView([]storage.Entry{{Item: frieren, AddedBy: "1"}}, 1, "", l)
	if embed.Title != "⭐ Family's watchlist" {
		t.Errorf("title: %q", embed.Title)
	}
	menu := comps[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if menu.CustomID != "wlremove:g7:" {
		t.Errorf("remove menu: %q", menu.CustomID)
	}
}

func TestCommandsWithListOption(t *testing.T) {
	b := &Bot{kinds: []pick.Kind{pick.Anime}}
	for _, c := range b.commands() {
		has := false
		for _, o := range c.Options {
			if o.Name == "list" && o.Type == discordgo.ApplicationCommandOptionString {
				has = true
			}
		}
		if has != usesList[c.Name] {
			t.Errorf("/%s: list option %v, resolved %v", c.Name, has, usesList[c.Name])
		}
	}
	if len(groupCommandDef().Options) > 25 {
		t.Error("too many /group subcommands")
	}
}
