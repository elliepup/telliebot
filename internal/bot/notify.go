package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/storage"
)

// dmMeID is the "DM me instead" button on a follow confirmation in a
// server. It always acts on the server's list where it's clicked.
const dmMeID = "dmme:"

const dmPrivacyHint = "I can't DM you. Turn on **Allow direct messages from server members** for a server we share " +
	"(Server name → Privacy Settings), then try again."

func isGroupScope(scope string) bool { return strings.HasPrefix(scope, "group:") }

// delivery works out how one follower hears about a new episode on a list:
// by DM, by a mention in the channel, or both.
//
//   - Servers default to the channel, and groups to DMs. Anyone can choose
//     DM, Channel or Both.
//   - If DMs to the person have failed, they get the channel until they
//     choose again.
//   - With no channel set, it's a DM rather than nothing.
//   - Someone's own list (from DMs) is always a DM.
//
// For a group, callers also check the person is in the channel's server.
func delivery(scope string, p storage.NotifyPref, hasChannel bool) (dm, mention bool) {
	guild := storage.IsGuildScope(scope)
	if !guild && !isGroupScope(scope) {
		return true, false
	}
	switch p.Mode {
	case storage.NotifyDM:
		dm = true
	case storage.NotifyBoth:
		dm, mention = true, true
	case storage.NotifyChannel:
		mention = true
	default:
		dm, mention = !guild, guild
	}
	if p.DMFailed && hasChannel {
		dm, mention = false, true
	}
	if !hasChannel {
		dm, mention = true, false
	}
	return dm, mention
}

// cannotDM reports whether Discord refused a DM because the person doesn't
// accept DMs from the bot (error 50007), as opposed to a passing failure.
func cannotDM(err error) bool {
	var rest *discordgo.RESTError
	return errors.As(err, &rest) && rest.Message != nil && rest.Message.Code == discordgo.ErrCodeCannotSendMessagesToThisUser
}

// inServer reports whether a user is in a server. When it can't be told
// (an outage), it says no, so callers fall back to a DM.
func (b *Bot) inServer(guildID, userID string) bool {
	if guildID == "" {
		return false
	}
	_, err := b.msg.GuildMember(guildID, userID)
	if err == nil {
		return true
	}
	var rest *discordgo.RESTError
	if !errors.As(err, &rest) || rest.Message == nil || rest.Message.Code != discordgo.ErrCodeUnknownMember {
		slog.Warn("look up member", "guild", guildID, "user", userID, "err", err)
	}
	return false
}

// serverName returns a server's name from the gateway cache, or "".
func (b *Bot) serverName(guildID string) string {
	if b.s == nil || b.s.State == nil {
		return ""
	}
	if g, err := b.s.State.Guild(guildID); err == nil {
		return g.Name
	}
	return ""
}

// scopeName names a list for people reading about it out of context.
func (b *Bot) scopeName(ctx context.Context, scope string) string {
	if name, ok := b.groupName(ctx, scope); ok {
		return name
	}
	if id, ok := strings.CutPrefix(scope, "guild:"); ok {
		if name := b.serverName(id); name != "" {
			return name
		}
		return "a server"
	}
	return "your own list"
}

// scopeLabel heads a DM about a list, so it makes sense on its own:
// "👥 **Family**" or "📺 **Movie Club** server".
func (b *Bot) scopeLabel(ctx context.Context, scope string) string {
	name := escape(b.scopeName(ctx, scope))
	if isGroupScope(scope) {
		return "👥 **" + name + "**"
	}
	if id, ok := strings.CutPrefix(scope, "guild:"); ok && b.serverName(id) != "" {
		return "📺 **" + name + "** server"
	}
	return "📺 " + name
}

// describeDelivery is how a setting reads in replies.
func describeDelivery(dm, mention bool, channelID string) string {
	ch := "the notification channel"
	if channelID != "" {
		ch = "<#" + channelID + ">"
	}
	switch {
	case dm && mention:
		return "By DM and in " + ch
	case dm:
		return "By DM"
	case mention:
		return "Pinged in " + ch
	}
	return "Not at all"
}

// notifyMeCommandDef is the /notify-me command definition.
func notifyMeCommandDef() *discordgo.ApplicationCommand {
	return &discordgo.ApplicationCommand{
		Name:        "notify-me",
		Description: "Choose how you hear about new episodes: by DM, a channel ping, or both",
		Options: []*discordgo.ApplicationCommandOption{
			{Type: discordgo.ApplicationCommandOptionString, Name: "how", Description: "Leave it out to see your settings for every list", Choices: []*discordgo.ApplicationCommandOptionChoice{
				{Name: "📬 By DM", Value: storage.NotifyDM},
				{Name: "📣 A ping in the notification channel", Value: storage.NotifyChannel},
				{Name: "Both", Value: storage.NotifyBoth},
			}},
			listOption(),
		},
	}
}

// handleNotifyMe runs /notify-me.
func (b *Bot) handleNotifyMe(i *discordgo.InteractionCreate, l list, how string) {
	if !b.ackEphemeral(i) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
	defer cancel()
	if how == "" {
		b.reply(i, b.notifyOverview(ctx, i), nil)
		return
	}
	e, _ := b.setNotify(ctx, userOf(i).ID, l, how)
	b.reply(i, e, nil)
}

// setNotify changes how a user hears about new episodes on a list. Choosing
// DMs sends a test DM first, and changes nothing if it can't be delivered.
func (b *Bot) setNotify(ctx context.Context, userID string, l list, mode string) (*discordgo.MessageEmbed, bool) {
	if !storage.ValidNotifyMode(mode) {
		return errorEmbed("Pick DM, Channel, or Both."), false
	}
	if !storage.IsGuildScope(l.Scope) && !l.isGroup() {
		return infoEmbed("📬 Always by DM", "Alerts for your own list always come by DM."), false
	}
	st, err := b.store.Settings(ctx, l.Scope)
	if err != nil {
		slog.Warn("load settings", "err", err)
	}
	if l.isGroup() && mode != storage.NotifyDM {
		if st.Channel() == "" {
			return labelEmbed(withHint(errorEmbed(fmt.Sprintf("**%s** doesn't have a channel, so its alerts come by DM.", escape(l.Name))),
				"An admin can set one with /group settings channel:"), l), false
		}
		if !b.inServer(st.ChannelGuild, userID) {
			return labelEmbed(errorEmbed(fmt.Sprintf("**%s**'s channel is in a server you're not in, so its alerts come to you by DM.", escape(l.Name))), l), false
		}
	}

	name := b.scopeName(ctx, l.Scope)
	if mode != storage.NotifyChannel {
		err := b.dm(userID, &discordgo.MessageSend{
			Content:         b.scopeLabel(ctx, l.Scope),
			Embeds:          []*discordgo.MessageEmbed{successEmbed("📬 You're set", fmt.Sprintf("You'll get new-episode alerts for **%s** here.", escape(name)))},
			AllowedMentions: &discordgo.MessageAllowedMentions{},
		})
		if cannotDM(err) {
			return labelEmbed(errorEmbed(dmPrivacyHint+"\nYour setting wasn't changed."), l), false
		}
		if err != nil {
			return labelEmbed(withHint(errorEmbed("Couldn't DM you just now, so your setting wasn't changed."), "Try again in a sec"), l), false
		}
	}
	if err := b.store.SetNotifyMode(ctx, userID, l.Scope, mode); err != nil {
		slog.Error("set notify mode", "err", err)
		return labelEmbed(withHint(errorEmbed("Couldn't save that."), "Try again in a sec"), l), false
	}

	channelID := st.Channel()
	dm, mention := delivery(l.Scope, storage.NotifyPref{Mode: mode}, channelID != "")
	e := successEmbed("🔔 Alerts updated", fmt.Sprintf("New episodes of what you follow in **%s**:\n%s", escape(name), describeDelivery(dm, mention, channelID)))
	if storage.IsGuildScope(l.Scope) && channelID == "" && mode != storage.NotifyDM {
		withHint(e, "No channel is set yet, so you'll get DMs until one is (/notifications)")
	}
	return labelEmbed(e, l), true
}

// notifyOverview shows a user's settings for every list they're in: the
// server they're in now, their groups, and any other server they've set.
func (b *Bot) notifyOverview(ctx context.Context, i *discordgo.InteractionCreate) *discordgo.MessageEmbed {
	u := userOf(i)
	prefs, err := b.store.NotifyPrefsOf(ctx, u.ID)
	if err != nil {
		slog.Error("load notify prefs", "err", err)
		return withHint(errorEmbed("Couldn't load your settings."), "Try again in a sec")
	}
	scopes := map[string]bool{}
	if i.GuildID != "" {
		scopes["guild:"+i.GuildID] = true
	}
	gs, err := b.store.GroupsOf(ctx, u.ID)
	if err != nil {
		slog.Warn("list groups", "err", err)
	}
	for _, g := range gs {
		scopes[storage.GroupScope(g.ID)] = true
	}
	for sc := range prefs {
		if storage.IsGuildScope(sc) {
			scopes[sc] = true
		}
	}

	type row struct{ name, line string }
	var rows []row
	for sc := range scopes {
		st, err := b.store.Settings(ctx, sc)
		if err != nil {
			slog.Warn("load settings", "err", err)
		}
		channelID := st.Channel()
		p := prefs[sc]
		dm, mention := delivery(sc, p, channelID != "")
		if mention && isGroupScope(sc) && !b.inServer(st.ChannelGuild, u.ID) {
			dm, mention = true, false
		}
		line := b.scopeLabel(ctx, sc) + " · " + describeDelivery(dm, mention, channelID)
		if p.DMFailed {
			line += " · ⚠️ DMs to you aren't getting through"
		}
		rows = append(rows, row{strings.ToLower(b.scopeName(ctx, sc)), line})
	}
	sort.Slice(rows, func(a, c int) bool { return rows[a].name < rows[c].name })

	e := infoEmbed("🔔 How you hear about new episodes", "")
	if len(rows) == 0 {
		e.Description = "Alerts for your own list always come by DM. Use this in a server, or join a group, to choose for those."
		return e
	}
	lines := make([]string, len(rows))
	for n, r := range rows {
		lines[n] = r.line
	}
	e.Description = truncate(strings.Join(lines, "\n"), maxDescription)
	return withHint(e, "Change one with /notify-me how: list:")
}

// handleDMMe switches the clicker to DMs for the server's list, from the
// button on a follow confirmation.
func (b *Bot) handleDMMe(i *discordgo.InteractionCreate, l list) {
	if !b.ack(i, discordgo.InteractionResponseDeferredMessageUpdate) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
	defer cancel()
	e, ok := b.setNotify(ctx, userOf(i).ID, l, storage.NotifyDM)
	if !ok {
		b.ephemeral(i, e, nil)
		return
	}
	// Update the follow card: pings now come by DM, and the button's done.
	var es []*discordgo.MessageEmbed
	if i.Message != nil && len(i.Message.Embeds) > 0 {
		card := restyle(i.Message.Embeds[0], i.Message.Embeds[0].Color, i.Message.Embeds[0].Title, i.Message.Embeds[0].Description)
		setField(card, "Pings", "By DM")
		es = []*discordgo.MessageEmbed{card}
	}
	var comps []discordgo.MessageComponent
	if i.Message != nil {
		comps = withoutButton(i.Message.Components, dmMeID)
	}
	edit := &discordgo.WebhookEdit{Components: &comps}
	if es != nil {
		edit.Embeds = &es
	}
	if _, err := b.s.InteractionResponseEdit(i.Interaction, edit); err != nil {
		slog.Error("update follow card", "err", err)
	}
}

// withoutButton removes the button with custom ID id, and any row it
// leaves empty.
func withoutButton(rows []discordgo.MessageComponent, id string) []discordgo.MessageComponent {
	out := []discordgo.MessageComponent{}
	for _, row := range mapButtons(rows, func(btn discordgo.Button) discordgo.Button { return btn }) {
		ar, ok := row.(discordgo.ActionsRow)
		if !ok {
			out = append(out, row)
			continue
		}
		var kept []discordgo.MessageComponent
		for _, c := range ar.Components {
			if btn, ok := c.(discordgo.Button); ok && btn.CustomID == id {
				continue
			}
			kept = append(kept, c)
		}
		if len(kept) > 0 {
			out = append(out, discordgo.ActionsRow{Components: kept})
		}
	}
	return out
}

// dmMeButton is the "DM me instead" button under a follow confirmation.
func dmMeButton() discordgo.Button {
	return discordgo.Button{
		Label:    "DM me instead",
		Style:    discordgo.SecondaryButton,
		CustomID: dmMeID,
		Emoji:    &discordgo.ComponentEmoji{Name: "📬"},
	}
}

// tellDMFailures tells a user, privately and once, about lists whose DMs to
// them stopped getting through.
func (b *Bot) tellDMFailures(i *discordgo.InteractionCreate) {
	u := userOf(i)
	if u == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
	defer cancel()
	e := b.dmFailureNotice(ctx, u.ID)
	if e == nil {
		return
	}
	b.ephemeral(i, e, nil)
}

// dmFailureNotice explains which lists' DMs failed, and marks them told.
// It's nil when there's nothing to tell.
func (b *Bot) dmFailureNotice(ctx context.Context, userID string) *discordgo.MessageEmbed {
	scopes, err := b.store.TakeDMFailures(ctx, userID)
	if err != nil {
		slog.Warn("load DM failures", "err", err)
		return nil
	}
	if len(scopes) == 0 {
		return nil
	}
	var lines []string
	for _, sc := range scopes {
		name := "**" + escape(b.scopeName(ctx, sc)) + "**"
		instead := "so you'll miss alerts until you fix it"
		if st, err := b.store.Settings(ctx, sc); err == nil && st.Channel() != "" {
			if storage.IsGuildScope(sc) || b.inServer(st.ChannelGuild, userID) {
				instead = "so you're getting pinged in <#" + st.Channel() + "> instead"
			}
		}
		lines = append(lines, fmt.Sprintf("• Your new-episode DMs for %s stopped working, %s.", name, instead))
	}
	lines = append(lines, "", dmPrivacyHint)
	e := warnEmbed("📬 Your DMs aren't getting through", strings.Join(lines, "\n"))
	return withHint(e, "Then choose again with /notify-me how:DM")
}
