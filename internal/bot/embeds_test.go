package bot

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/storage"
)

// embedText flattens an embed into text so tests can look for phrases:
// title, description, "name: value" per field, then the footer.
func embedText(e *discordgo.MessageEmbed) string {
	if e == nil {
		return ""
	}
	var parts []string
	for _, s := range []string{e.Title, e.Description} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	for _, f := range e.Fields {
		parts = append(parts, f.Name+": "+f.Value)
	}
	if e.Footer != nil && e.Footer.Text != "" {
		parts = append(parts, e.Footer.Text)
	}
	return strings.Join(parts, "\n")
}

func TestStyleKit(t *testing.T) {
	cases := []struct {
		e     *discordgo.MessageEmbed
		color int
	}{
		{successEmbed("a", "b"), colorSuccess},
		{infoEmbed("a", "b"), colorInfo},
		{warnEmbed("a", "b"), colorWarn},
		{errorEmbed("b"), colorError},
	}
	for _, c := range cases {
		if c.e.Color != c.color || c.e.Description != "b" {
			t.Errorf("got %+v", c.e)
		}
	}

	e := addFooter(successEmbed("t", ""), "one", "", "two")
	labelFooter(e, groupLabel("Family"))
	labelFooter(e, groupLabel("Family")) // only once
	if e.Footer.Text != "👥 Family · one · two" {
		t.Errorf("footer %q", e.Footer.Text)
	}
	if got := withHint(errorEmbed("x"), "Try again").Footer.Text; got != "💡 Try again" {
		t.Errorf("hint %q", got)
	}
}

func TestListFieldsSplitsLongLists(t *testing.T) {
	var lines []string
	for n := range 50 {
		lines = append(lines, fmt.Sprintf("<@%019d>", n))
	}
	fs := listFields("Members (50)", lines)
	if len(fs) < 2 || fs[0].Name != "Members (50)" {
		t.Fatalf("got %d fields, first %q", len(fs), fs[0].Name)
	}
	total := 0
	for _, f := range fs {
		if len(f.Value) > maxFieldValue || f.Name == "" {
			t.Errorf("bad field %q: %d chars", f.Name, len(f.Value))
		}
		total += strings.Count(f.Value, "<@")
	}
	if total != 50 {
		t.Errorf("%d of 50 members shown", total)
	}
	if listFields("Admins (0)", nil) != nil {
		t.Error("no lines, no field")
	}
}

func TestRestyleKeepsTheOriginal(t *testing.T) {
	card := inviteCard("Family", "1", "2", 3, start)
	e := restyle(card, colorSuccess, "Joined", "done", "Expires")
	setField(e, "Members", "4 of 50")
	if card.Color != colorInfo || len(card.Fields) != 2 || card.Fields[0].Value != "3 of 50" {
		t.Errorf("the original changed: %+v", card)
	}
	if e.Color != colorSuccess || len(e.Fields) != 1 || e.Fields[0].Value != "4 of 50" || e.Footer.Text != "👥 Family" {
		t.Errorf("got %+v", e)
	}
	if e := restyle(nil, colorWarn, "Expired", "gone"); e.Title != "Expired" || e.Color != colorWarn {
		t.Errorf("no card: %+v", e)
	}
}

func TestMembersEmbedFitsDiscordLimits(t *testing.T) {
	m := storage.Membership{Group: storage.Group{Name: strings.Repeat("x", maxGroupNameLen), Invites: storage.InvitesAnyone}}
	ms := []storage.GroupMember{{UserID: fmt.Sprintf("%019d", 0), Role: storage.Owner}}
	for n := 1; n < storage.MaxMembers; n++ {
		role := storage.Member
		if n%2 == 0 {
			role = storage.Admin
		}
		ms = append(ms, storage.GroupMember{UserID: fmt.Sprintf("%019d", n), Role: role})
	}
	e := membersEmbed(m, ms)
	if len(e.Fields) > maxEmbedFields || embedSize(e) > maxEmbedTotal {
		t.Errorf("%d fields, %d chars", len(e.Fields), embedSize(e))
	}
	for _, f := range e.Fields {
		if len(f.Value) > maxFieldValue {
			t.Errorf("field %q is %d chars", f.Name, len(f.Value))
		}
	}
	if got := strings.Count(embedText(e), "<@"); got != storage.MaxMembers {
		t.Errorf("%d of %d members shown", got, storage.MaxMembers)
	}
}

func TestSettingsEmbed(t *testing.T) {
	got := embedText(settingsEmbed(storage.Settings{ChannelID: "c1", Timezone: "Europe/Berlin"}, true, nil))
	for _, want := range []string{"Channel: <#c1>", "Time zone: Europe/Berlin", "noon"} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in %q", want, got)
		}
	}
	e := settingsEmbed(storage.Settings{}, false, []string{"Channels only apply in a server; here I DM you."})
	if got := embedText(e); !strings.Contains(got, "Channel: By DM") || !strings.Contains(got, "Time zone: UTC") || !strings.HasPrefix(e.Description, "Channels only") {
		t.Errorf("DMs: %q", got)
	}
}

func TestSearchMissEmbed(t *testing.T) {
	e := searchMissEmbed(strings.Repeat("*", 300))
	if e.Color != colorWarn || e.Footer == nil || !strings.Contains(e.Footer.Text, "💡") {
		t.Errorf("got %+v", e)
	}
	if n := len([]rune(e.Description)); n > 300 {
		t.Errorf("the query should be shortened: %d chars", n)
	}
}
