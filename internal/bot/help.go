package bot

import (
	"context"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// helpURL is the full guide, linked from /help.
const helpURL = "https://github.com/elliepup/telliebot#usage"

var helpCommandDef = &discordgo.ApplicationCommand{
	Name:        "help",
	Description: "What telliebot can do and how to use it",
}

// setCommandIDs remembers the IDs Discord gave the commands, so /help can
// link them. Interactions can arrive while Open is still registering, so
// it's swapped in whole.
func (b *Bot) setCommandIDs(cmds []*discordgo.ApplicationCommand) {
	ids := make(map[string]string, len(cmds))
	for _, c := range cmds {
		ids[c.Name] = c.ID
	}
	b.commandIDs.Store(&ids)
}

// mention is a clickable command mention, like </group invite:123>, or
// the plain name in backticks before the IDs are known.
func (b *Bot) mention(command string) string {
	if ids := b.commandIDs.Load(); ids != nil {
		top, _, _ := strings.Cut(command, " ")
		if id := (*ids)[top]; id != "" {
			return "</" + command + ":" + id + ">"
		}
	}
	return "`/" + command + "`"
}

func (b *Bot) handleHelp(i *discordgo.InteractionCreate) {
	ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
	defer cancel()
	b.replyEmbed(i, b.helpEmbed(ctx, i))
}

// helpEmbed is the /help card: what each area does, its commands, and
// which list they use for this person here.
func (b *Bot) helpEmbed(ctx context.Context, i *discordgo.InteractionCreate) *discordgo.MessageEmbed {
	m := b.mention
	inGuild := i.GuildID != ""

	where := "your own list, since you're in DMs"
	if inGuild {
		where = "this server's list"
	}
	l, _ := b.resolveList(ctx, i, "")
	if l.Name != "" {
		where = "**" + escape(l.Name) + "**, your active group"
	}
	shared := "In a server, the watchlist and seen list are shared by everyone there. In DMs, they're yours."

	e := infoEmbed("🐾 What I can do",
		"I pick something to watch (anime, a movie or a show) and ping you when new episodes come out.\n"+
			"Commands here use "+where+". Add `list:` to any of them to use another one once.")
	e.URL = helpURL
	e.Fields = []*discordgo.MessageEmbedField{
		field("🎲 Picking", m("pick")+" picks at random, by mood, type, rating, length and era.\n"+
			m("vote")+" posts a few picks for everyone to vote on.\n"+
			m("search")+" looks up a title by name.\n"+
			"Cards have 🔄 Reroll, 👁️ Seen it, ⭐ Save and ✨ More like this.", false),
		field("⭐ Watchlist", m("watchlist")+" shows what's saved, and `/pick from:watchlist` picks from it. "+
			"Marking a title seen means it isn't picked again. "+shared, false),
		field("🔔 New episodes", m("follow")+" a show or anime still airing to get pinged when episodes come out, and "+
			m("unfollow")+" to stop.\n"+
			m("following")+" lists what you follow, and "+m("schedule")+" shows the week ahead.\n"+
			m("notify-me")+" chooses a DM, a channel ping, or both.\n"+
			m("notifications")+" sets the server's channel and time zone (Manage Server).", false),
		field("👥 Groups", "A group shares a watchlist and follows between friends, across servers and DMs.\n"+
			m("group create")+" makes one and "+m("group invite")+" adds people. "+
			m("group use")+" makes it your list everywhere.\n"+
			m("group settings")+" has its invites, time zone and channel.", false),
	}
	return addFooter(e, "Only you can see this", "Click the title for the full guide")
}
