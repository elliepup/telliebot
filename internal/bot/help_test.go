package bot

import (
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/storage"
)

func inDM(u actor) *discordgo.InteractionCreate {
	return &discordgo.InteractionCreate{Interaction: &discordgo.Interaction{User: &discordgo.User{ID: u.ID}}}
}

func TestHelpMentionsEveryCommand(t *testing.T) {
	tb := newTestBot(t)
	text := embedText(tb.helpEmbed(ctx, inGuild(sam)))
	for _, c := range tb.commands() {
		if c.Name != "help" && !strings.Contains(text, "/"+c.Name) {
			t.Errorf("/help doesn't mention /%s", c.Name)
		}
	}
}

func TestHelpLinksCommandsOnceRegistered(t *testing.T) {
	tb := newTestBot(t)
	if got := tb.mention("group invite"); got != "`/group invite`" {
		t.Errorf("before registering: %q", got)
	}
	tb.setCommandIDs([]*discordgo.ApplicationCommand{{Name: "pick", ID: "11"}, {Name: "group", ID: "22"}})
	if got := tb.mention("pick"); got != "</pick:11>" {
		t.Errorf("pick: %q", got)
	}
	if got := tb.mention("group invite"); got != "</group invite:22>" {
		t.Errorf("subcommand: %q", got)
	}
	if got := tb.mention("vote"); got != "`/vote`" {
		t.Errorf("unknown ID: %q", got)
	}
}

func TestHelpSaysWhichList(t *testing.T) {
	tb := newTestBot(t)
	if e := tb.helpEmbed(ctx, inGuild(sam)); !strings.Contains(e.Description, "this server's list") {
		t.Errorf("server: %q", e.Description)
	}
	if e := tb.helpEmbed(ctx, inDM(sam)); !strings.Contains(e.Description, "your own list") {
		t.Errorf("DM: %q", e.Description)
	}
	id := familyWithSam(t, tb)
	tb.store.SetActiveList(ctx, sam.ID, storage.GroupScope(id))
	if e := tb.helpEmbed(ctx, inGuild(sam)); !strings.Contains(e.Description, "**Family**, your active group") {
		t.Errorf("group: %q", e.Description)
	}
}

func TestHelpFitsDiscordLimits(t *testing.T) {
	tb := newTestBot(t)
	// Mentions with real-length IDs are longer than the fallback.
	var cmds []*discordgo.ApplicationCommand
	for _, c := range tb.commands() {
		cmds = append(cmds, &discordgo.ApplicationCommand{Name: c.Name, ID: "1234567890123456789"})
	}
	tb.setCommandIDs(cmds)
	e := tb.helpEmbed(ctx, inGuild(sam))
	if n := embedSize(e); n > maxEmbedTotal {
		t.Errorf("embed is %d characters", n)
	}
	for _, f := range e.Fields {
		if n := len([]rune(f.Value)); n > 1024 {
			t.Errorf("field %q is %d characters", f.Name, n)
		}
	}
}
