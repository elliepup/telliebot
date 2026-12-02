package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/storage"
)

// errNoChannel means a server has no working notification channel.
var errNoChannel = errors.New("no notification channel")

// postPerms are what the bot needs in a notification channel.
var postPerms = []struct {
	bit  int64
	name string
}{
	{discordgo.PermissionViewChannel, "View Channel"},
	{discordgo.PermissionSendMessages, "Send Messages"},
	{discordgo.PermissionEmbedLinks, "Embed Links"},
}

// missingPerms lists the permissions needed to post alerts that perms
// lacks. Administrator covers everything.
func missingPerms(perms int64) []string {
	if perms&discordgo.PermissionAdministrator != 0 {
		return nil
	}
	var out []string
	for _, p := range postPerms {
		if perms&p.bit == 0 {
			out = append(out, p.name)
		}
	}
	return out
}

// channelFailure says why a post failed for good: the channel is gone, or
// the bot can't see it or post in it. ok is false for anything that might
// work next time, like a network error.
func channelFailure(err error) (reason string, ok bool) {
	var rest *discordgo.RESTError
	if !errors.As(err, &rest) || rest.Message == nil {
		return "", false
	}
	switch rest.Message.Code {
	case discordgo.ErrCodeUnknownChannel:
		return storage.ChannelDeleted, true
	case discordgo.ErrCodeMissingAccess:
		return storage.ChannelNoAccess, true
	case discordgo.ErrCodeMissingPermissions:
		return storage.ChannelPermissions, true
	}
	return "", false
}

// botPermsIn returns the bot's permissions in a channel, from the gateway
// cache. ok is false when they can't be worked out, in which case callers
// carry on without checking.
func (b *Bot) botPermsIn(channelID string) (perms int64, ok bool) {
	if b.permsIn != nil {
		return b.permsIn(channelID)
	}
	if b.s == nil || b.s.State == nil || b.s.State.User == nil {
		return 0, false
	}
	perms, err := b.s.State.UserChannelPermissions(b.s.State.User.ID, channelID)
	if err != nil {
		slog.Warn("check channel permissions", "channel", channelID, "err", err)
		return 0, false
	}
	return perms, true
}

// recheckChannel clears a recorded failure to post in a channel once the
// bot can post there again, so fixing its permissions is enough to bring
// alerts back. A deleted channel has to be replaced, so it's left alone.
func (b *Bot) recheckChannel(ctx context.Context, scope string, st *storage.Settings) {
	if st.ChannelError == "" || st.ChannelError == storage.ChannelDeleted {
		return
	}
	perms, ok := b.botPermsIn(st.ChannelID)
	if !ok || missingPerms(perms) != nil {
		return
	}
	if err := b.store.ClearChannelFailure(ctx, scope); err != nil {
		slog.Warn("clear channel failure", "err", err)
		return
	}
	slog.Info("notification channel works again", "scope", scope, "channel", st.ChannelID)
	st.ChannelError, st.ChannelErrorAt = "", time.Time{}
}

// cantPostMessage explains that the bot lacks permissions in a channel.
func cantPostMessage(channelID string, missing []string) string {
	return fmt.Sprintf("I can't post alerts in <#%s>: I'm missing **%s** there. Give me those permissions, or pick another channel.",
		channelID, strings.Join(missing, "**, **"))
}

// channelProblem describes a failing channel for /notifications, or "" if
// it works.
func channelProblem(st storage.Settings) string {
	when := ""
	if !st.ChannelErrorAt.IsZero() {
		when = fmt.Sprintf(" on <t:%d:D>", st.ChannelErrorAt.Unix())
	}
	switch st.ChannelError {
	case "":
		return ""
	case storage.ChannelDeleted:
		return fmt.Sprintf("⚠️ The notification channel was deleted%s. Until you pick a new one, alerts go out by DM.", when)
	case storage.ChannelNoAccess:
		return fmt.Sprintf("⚠️ I couldn't see <#%s>%s. Give me **View Channel** there, or pick another channel. Until then, alerts go out by DM; once I can see it again, they go back there on their own.", st.ChannelID, when)
	}
	return fmt.Sprintf("⚠️ I couldn't post in <#%s>%s: I'm missing permission to send messages or embeds there. Fix my permissions, or pick another channel. Until then, alerts go out by DM; once I can post there again, they go back there on their own.", st.ChannelID, when)
}

// channelWarning is the one-time public notice in a server whose channel
// is failing. It mentions nobody.
func channelWarning(st storage.Settings) *discordgo.MessageEmbed {
	where := "<#" + st.ChannelID + ">"
	if st.ChannelError == storage.ChannelDeleted {
		where = "the notification channel, which was deleted"
	}
	e := warnEmbed("⚠️ New-episode alerts can't be posted", fmt.Sprintf(
		"I can't post alerts in %s, so for now they go out by DM. Someone with **Manage Server** can fix this with `/notifications`.", where))
	return e
}

// warnChannelFailure tells a server, once and publicly, that its channel
// is failing. It runs after any command used there.
func (b *Bot) warnChannelFailure(i *discordgo.InteractionCreate) {
	if i.GuildID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
	defer cancel()
	scope := "guild:" + i.GuildID
	warn, err := b.store.TakeChannelWarning(ctx, scope)
	if err != nil || !warn {
		if err != nil {
			slog.Warn("check channel warning", "err", err)
		}
		return
	}
	st, err := b.store.Settings(ctx, scope)
	if err != nil {
		slog.Warn("load settings", "err", err)
		return
	}
	_, err = b.s.FollowupMessageCreate(i.Interaction, true, &discordgo.WebhookParams{
		Embeds:          []*discordgo.MessageEmbed{channelWarning(st)},
		AllowedMentions: &discordgo.MessageAllowedMentions{},
	})
	if err != nil {
		slog.Warn("send channel warning", "err", err)
	}
}
