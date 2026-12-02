package bot

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/storage"
)

var (
	nick = actor{ID: "100", Name: "Nick"}
	sam  = actor{ID: "200", Name: "Sam"}
	eve  = actor{ID: "300", Name: "Eve"}
)

// cmd builds /group arguments: cmd("invite", "user", "200", "group", "1").
func cmd(sub string, kv ...string) groupArgs {
	a := groupArgs{sub: sub, opts: map[string]*discordgo.ApplicationCommandInteractionDataOption{}, users: map[string]*discordgo.User{}}
	for k := 0; k+1 < len(kv); k += 2 {
		typ := discordgo.ApplicationCommandOptionString
		var value any = kv[k+1]
		switch kv[k] {
		case "user":
			typ = discordgo.ApplicationCommandOptionUser
			a.users[kv[k+1]] = &discordgo.User{ID: kv[k+1]}
		case "channel":
			typ = discordgo.ApplicationCommandOptionChannel
		case "no_channel":
			typ, value = discordgo.ApplicationCommandOptionBoolean, kv[k+1] == "true"
		case "guild": // where the command was used, not an option
			a.guildID = kv[k+1]
			continue
		}
		a.opts[kv[k]] = &discordgo.ApplicationCommandInteractionDataOption{Name: kv[k], Type: typ, Value: value}
	}
	return a
}

// buttonIDs returns the custom IDs of a reply's buttons.
func buttonIDs(r groupReply) []string {
	var ids []string
	for _, row := range r.Components {
		for _, c := range row.(discordgo.ActionsRow).Components {
			ids = append(ids, c.(discordgo.Button).CustomID)
		}
	}
	return ids
}

func mustContain(t *testing.T, r groupReply, want string) {
	t.Helper()
	if got := replyText(r); !strings.Contains(got, want) {
		t.Errorf("want %q in %q", want, got)
	}
}

// replyText is a reply's content and embed as text.
func replyText(r groupReply) string {
	return strings.TrimSpace(r.Content + "\n" + embedText(r.Embed))
}

// family makes Nick's group "Family" and returns its ID as a string.
func family(t *testing.T, tb *testBot) string {
	t.Helper()
	mustContain(t, tb.groupCommand(ctx, nick, cmd("create", "name", "  Family  ")), "Made Family")
	gs, _ := tb.store.GroupsOf(ctx, nick.ID)
	if len(gs) != 1 {
		t.Fatalf("groups: %+v", gs)
	}
	return strconv.FormatInt(gs[0].ID, 10)
}

// joinViaButton invites someone and has them click Join.
func joinViaButton(t *testing.T, tb *testBot, by, who actor, gid string) {
	t.Helper()
	inv := tb.groupCommand(ctx, by, cmd("invite", "user", who.ID, "group", gid))
	r := tb.groupButton(ctx, who, buttonIDs(inv)[0], inv.Embed)
	if !r.Update || !strings.Contains(replyText(r), "joined") {
		t.Fatalf("join: %+v", r)
	}
}

func TestCreateAndList(t *testing.T) {
	tb := newTestBot(t)
	mustContain(t, tb.groupCommand(ctx, nick, cmd("create", "name", "   ")), "1 to 50")
	mustContain(t, tb.groupCommand(ctx, nick, cmd("create", "name", strings.Repeat("x", 51))), "1 to 50")
	family(t, tb)
	r := tb.groupCommand(ctx, nick, cmd("list"))
	mustContain(t, r, "• **Family** · owner · 1 member")
	if r.Public || r.Embed.Color != colorInfo {
		t.Errorf("lists are private info cards: %+v", r)
	}
	tb.groupCommand(ctx, nick, cmd("use", "group", "Family"))
	mustContain(t, tb.groupCommand(ctx, nick, cmd("list")), "▶️ **Family** · owner · 1 member · active")
	mustContain(t, tb.groupCommand(ctx, sam, cmd("list")), "not in any groups")
}

func TestPersonalInviteFlow(t *testing.T) {
	tb := newTestBot(t)
	gid := family(t, tb)

	inv := tb.groupCommand(ctx, nick, cmd("invite", "user", sam.ID, "group", gid))
	if !inv.Public || len(inv.Mentions) != 1 || inv.Mentions[0] != sam.ID {
		t.Fatalf("an invite should be public and ping only Sam: %+v", inv)
	}
	if inv.Content != "<@200>" {
		t.Errorf("the ping stays in the content: %q", inv.Content)
	}
	mustContain(t, inv, "<@100> invited <@200> to join **Family**")
	mustContain(t, inv, "Members: 1 of 50")
	mustContain(t, inv, "Expires: <t:")
	mustContain(t, inv, "👥 Family")
	ids := buttonIDs(inv)
	if len(ids) != 2 || !strings.HasPrefix(ids[0], groupJoinPrefix) || !strings.HasPrefix(ids[1], groupDeclinePrefix) {
		t.Fatalf("buttons: %v", ids)
	}

	if r := tb.groupButton(ctx, eve, ids[0], inv.Embed); r.Update || !strings.Contains(replyText(r), "for someone else") {
		t.Errorf("Eve clicking Join: %+v", r)
	}
	r := tb.groupButton(ctx, sam, ids[0], inv.Embed)
	if !r.Update || r.Content != "" || len(r.Components) != 0 || r.Embed.Color != colorSuccess {
		t.Errorf("Sam clicking Join: %+v", r)
	}
	mustContain(t, r, "Sam joined Family")
	mustContain(t, r, "<@200> joined **Family**.")
	mustContain(t, r, "Members: 2 of 50")
	if strings.Contains(replyText(r), "Expires") {
		t.Errorf("a joined invite doesn't expire: %q", replyText(r))
	}
	if r := tb.groupButton(ctx, sam, ids[0], inv.Embed); !r.Update || !strings.Contains(replyText(r), "expired") {
		t.Errorf("clicking a used invite: %+v", r)
	}
	mustContain(t, tb.groupCommand(ctx, nick, cmd("members")), "Members (1): <@200>")
}

func TestDeclineInvite(t *testing.T) {
	tb := newTestBot(t)
	gid := family(t, tb)
	inv := tb.groupCommand(ctx, nick, cmd("invite", "user", sam.ID, "group", gid))
	ids := buttonIDs(inv)

	if r := tb.groupButton(ctx, eve, ids[1], inv.Embed); r.Update {
		t.Errorf("only Sam can decline: %+v", r)
	}
	r := tb.groupButton(ctx, sam, ids[1], inv.Embed)
	if !r.Update || r.Embed.Description != "<@200> declined the invite to **Family**." || r.Embed.Color != colorWarn {
		t.Errorf("decline: %+v", r)
	}
	if r := tb.groupButton(ctx, sam, ids[0], nil); !strings.Contains(replyText(r), "expired") {
		t.Errorf("join after declining: %+v", r)
	}
}

func TestInviteExpires(t *testing.T) {
	tb := newTestBot(t)
	gid := family(t, tb)
	inv := tb.groupCommand(ctx, nick, cmd("invite", "user", sam.ID, "group", gid))
	tb.at(inviteTTL + time.Minute)
	if r := tb.groupButton(ctx, sam, buttonIDs(inv)[0], inv.Embed); !r.Update || !strings.Contains(replyText(r), "expired") || r.Embed.Footer.Text != "👥 Family" {
		t.Errorf("got %+v", r)
	}
}

func TestCodeInvite(t *testing.T) {
	tb := newTestBot(t)
	family(t, tb)
	r := tb.groupCommand(ctx, nick, cmd("invite")) // only group, so no group option needed
	if r.Public || len(r.Mentions) != 0 {
		t.Errorf("code invites are private: %+v", r)
	}
	text := replyText(r)
	start := strings.Index(text, "`") + 1
	code := text[start : start+inviteCodeLen]
	for _, c := range code {
		if !strings.ContainsRune(inviteAlphabet, c) {
			t.Fatalf("bad code %q", code)
		}
	}

	typed := strings.ToLower(code[:4]) + " " + strings.ToLower(code[4:])
	mustContain(t, tb.groupCommand(ctx, sam, cmd("join", "code", typed)), "You joined Family\nYou're one of 2 members")
	mustContain(t, tb.groupCommand(ctx, sam, cmd("join", "code", code)), "already in **Family**")
	mustContain(t, tb.groupCommand(ctx, eve, cmd("join", "code", "NOPE1234")), "expired or been used up")
}

func TestInviteChecks(t *testing.T) {
	tb := newTestBot(t)
	gid := family(t, tb)
	joinViaButton(t, tb, nick, sam, gid)

	mustContain(t, tb.groupCommand(ctx, sam, cmd("invite", "user", eve.ID)), "Only admins can invite")
	mustContain(t, tb.groupCommand(ctx, nick, cmd("settings", "invites", storage.InvitesAnyone)), "Invites: Any member can invite")
	if r := tb.groupCommand(ctx, sam, cmd("invite", "user", eve.ID)); !r.Public {
		t.Errorf("with invites: anyone, members can invite: %+v", r)
	}

	bot := cmd("invite", "user", "999")
	bot.users["999"].Bot = true
	mustContain(t, tb.groupCommand(ctx, nick, bot), "Bots can't join")
	mustContain(t, tb.groupCommand(ctx, nick, cmd("invite", "user", nick.ID)), "already in **Family**")
	mustContain(t, tb.groupCommand(ctx, nick, cmd("invite", "user", sam.ID)), "<@200> is already in **Family**")
	mustContain(t, tb.groupCommand(ctx, sam, cmd("settings", "invites", storage.InvitesAdmins)), "Only admins can change")
}

func TestChooseGroup(t *testing.T) {
	tb := newTestBot(t)
	gid := family(t, tb)
	tb.groupCommand(ctx, nick, cmd("create", "name", "Friends"))

	mustContain(t, tb.groupCommand(ctx, nick, cmd("members")), "Pick one with the `group` option")
	mustContain(t, tb.groupCommand(ctx, nick, cmd("members", "group", "friends")), "Who's in Friends")
	mustContain(t, tb.groupCommand(ctx, nick, cmd("members", "group", gid)), "Who's in Family")
	mustContain(t, tb.groupCommand(ctx, nick, cmd("members", "group", "Work")), "not in a group called **Work**")
	mustContain(t, tb.groupCommand(ctx, sam, cmd("members", "group", gid)), "not in any groups")
}

func TestKickRules(t *testing.T) {
	tb := newTestBot(t)
	gid := family(t, tb)
	joinViaButton(t, tb, nick, sam, gid)
	joinViaButton(t, tb, nick, eve, gid)
	mustContain(t, tb.groupCommand(ctx, nick, cmd("role", "user", sam.ID, "role", "admin")), "<@200> is now an admin")

	mustContain(t, tb.groupCommand(ctx, eve, cmd("kick", "user", sam.ID)), "Only admins can remove members")
	mustContain(t, tb.groupCommand(ctx, sam, cmd("kick", "user", nick.ID)), "The owner can't be removed")
	mustContain(t, tb.groupCommand(ctx, nick, cmd("role", "user", eve.ID, "role", "admin")), "an admin")
	mustContain(t, tb.groupCommand(ctx, sam, cmd("kick", "user", eve.ID)), "Only the owner can remove admins")
	mustContain(t, tb.groupCommand(ctx, nick, cmd("role", "user", eve.ID, "role", "member")), "<@300> is now a member")
	mustContain(t, tb.groupCommand(ctx, sam, cmd("kick", "user", sam.ID)), "/group leave")
	mustContain(t, tb.groupCommand(ctx, sam, cmd("kick", "user", eve.ID)), "Removed <@300>")
	mustContain(t, tb.groupCommand(ctx, nick, cmd("kick", "user", eve.ID)), "isn't in **Family**")
	mustContain(t, tb.groupCommand(ctx, nick, cmd("kick", "user", sam.ID)), "Removed <@200>")
}

func TestCanKick(t *testing.T) {
	o, a, m := storage.Owner, storage.Admin, storage.Member
	cases := []struct {
		by, target storage.Role
		want       bool
	}{{o, a, true}, {o, m, true}, {o, o, false}, {a, m, true}, {a, a, false}, {a, o, false}, {m, m, false}}
	for _, c := range cases {
		if got := canKick(c.by, c.target); got != c.want {
			t.Errorf("%s kicking %s: got %v", c.by, c.target, got)
		}
	}
}

func TestOwnerOnlyCommands(t *testing.T) {
	tb := newTestBot(t)
	gid := family(t, tb)
	joinViaButton(t, tb, nick, sam, gid)

	mustContain(t, tb.groupCommand(ctx, sam, cmd("role", "user", sam.ID, "role", "admin")), "Only the owner")
	mustContain(t, tb.groupCommand(ctx, sam, cmd("rename", "name", "Mine")), "Only the owner")
	mustContain(t, tb.groupCommand(ctx, sam, cmd("transfer", "user", sam.ID)), "Only the owner")
	mustContain(t, tb.groupCommand(ctx, sam, cmd("delete")), "Only the owner")

	mustContain(t, tb.groupCommand(ctx, nick, cmd("rename", "name", "The Fam")), "**Family** is now **The Fam**.\n👥 The Fam")
	mustContain(t, tb.groupCommand(ctx, nick, cmd("transfer", "user", eve.ID)), "isn't in **The Fam**")
	mustContain(t, tb.groupCommand(ctx, nick, cmd("transfer", "user", sam.ID)), "<@200> now owns **The Fam**")
	mustContain(t, tb.groupCommand(ctx, nick, cmd("members")), "Owner: 👑 <@200>\nAdmins (1): 🛡️ <@100>")
}

func TestLeave(t *testing.T) {
	tb := newTestBot(t)
	gid := family(t, tb)
	joinViaButton(t, tb, nick, sam, gid)

	mustContain(t, tb.groupCommand(ctx, nick, cmd("leave")), "/group transfer")
	mustContain(t, tb.groupCommand(ctx, sam, cmd("leave")), "You left Family")

	// Alone, the owner is offered deleting instead.
	r := tb.groupCommand(ctx, nick, cmd("leave"))
	mustContain(t, r, "Delete Family?")
	if ids := buttonIDs(r); len(ids) != 2 || ids[0] != groupDeletePrefix+gid {
		t.Errorf("buttons: %v", ids)
	}
}

func TestDeleteFlow(t *testing.T) {
	tb := newTestBot(t)
	gid := family(t, tb)
	joinViaButton(t, tb, nick, sam, gid)
	scope := "group:" + gid
	tb.store.AddToWatchlist(ctx, scope, frieren.ID, nick.ID)
	tb.store.Follow(ctx, scope, frieren.ID, sam.ID)

	r := tb.groupCommand(ctx, nick, cmd("delete"))
	mustContain(t, r, "Delete Family?")
	mustContain(t, r, "Saved titles: 1\nFollows: 1\nMembers: 2")
	if r.Public || r.Embed.Color != colorWarn {
		t.Errorf("the prompt is a private warning: %+v", r)
	}
	ids := buttonIDs(r)

	if r := tb.groupButton(ctx, nick, groupCancelID, r.Embed); !r.Update || !strings.Contains(replyText(r), "Nothing was deleted") {
		t.Errorf("cancel: %+v", r)
	}
	if r := tb.groupButton(ctx, sam, ids[0], r.Embed); !strings.Contains(replyText(r), "Only the owner") {
		t.Errorf("a member confirming: %+v", r)
	}
	if r := tb.groupButton(ctx, nick, ids[0], r.Embed); !r.Update || r.Embed.Title != "🗑️ Deleted Family" || r.Embed.Color != colorSuccess {
		t.Errorf("delete: %+v", r)
	}
	mustContain(t, tb.groupCommand(ctx, sam, cmd("list")), "not in any groups")
	if ok, _ := tb.store.InWatchlist(ctx, scope, frieren.ID); ok {
		t.Error("the group's watchlist should be gone")
	}
}

func TestGroupChoices(t *testing.T) {
	tb := newTestBot(t)
	gid := family(t, tb)
	tb.groupCommand(ctx, nick, cmd("create", "name", "Friends"))
	got := tb.groupChoices(ctx, nick.ID, "fam")
	if len(got) != 1 || got[0].Value != gid || got[0].Name != "Family · owner · 1 member" {
		t.Errorf("got %+v", got)
	}
	if got := tb.groupChoices(ctx, sam.ID, ""); len(got) != 0 {
		t.Errorf("no groups: %+v", got)
	}
}

func TestFindFocusedInSubcommand(t *testing.T) {
	opts := []*discordgo.ApplicationCommandInteractionDataOption{{
		Name: "invite", Type: discordgo.ApplicationCommandOptionSubCommand,
		Options: []*discordgo.ApplicationCommandInteractionDataOption{
			{Name: "user", Value: "1"},
			{Name: "group", Value: "fa", Focused: true},
		},
	}}
	if f := findFocused(opts); f == nil || f.Name != "group" {
		t.Errorf("got %+v", f)
	}
}

func TestGroupCommandFitsDiscordLimits(t *testing.T) {
	def := groupCommandDef()
	if len(def.Options) > 25 {
		t.Errorf("%d subcommands (max 25)", len(def.Options))
	}
	check := func(what, s string) {
		if n := len([]rune(s)); n > 100 {
			t.Errorf("%s is %d chars (max 100): %q", what, n, s)
		}
	}
	check("description", def.Description)
	for _, sub := range def.Options {
		check(sub.Name, sub.Description)
		required := true
		for _, o := range sub.Options {
			check(sub.Name+" "+o.Name, o.Description)
			for _, c := range o.Choices {
				check(sub.Name+" "+o.Name+" choice", c.Name)
			}
			if o.Required && !required {
				t.Errorf("/group %s: required option %s comes after an optional one", sub.Name, o.Name)
			}
			required = o.Required
		}
	}
	check("join button ID", groupJoinPrefix+newInviteCode())
	check("delete button ID", groupDeletePrefix+"9223372036854775807")
}
