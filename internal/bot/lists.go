package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/storage"
)

// defaultListValue is the list option's value for the list where you are:
// the server's, or your own in DMs.
const defaultListValue = "default"

// list is the list a command or button works on.
type list struct {
	Scope string // the storage scope
	// Token identifies the list in button custom IDs: "" for the default
	// list where the button is clicked, or "g<id>" for a group.
	Token string
	Name  string // the group's name; "" for the default list
	Note  string // a one-off explanation to show, e.g. that a group is gone
}

func (l list) isGroup() bool { return l.Token != "" }

func groupToken(id int64) string { return "g" + strconv.FormatInt(id, 10) }

func parseGroupToken(tok string) (int64, bool) {
	s, ok := strings.CutPrefix(tok, "g")
	if !ok || s == "" {
		return 0, false
	}
	id, err := strconv.ParseInt(s, 10, 64)
	return id, err == nil && id > 0
}

// withList builds a custom ID: prefix, then the list token if any, then
// rest. With no token it's the same as before groups existed, so buttons
// on old messages keep working.
func withList(prefix, tok, rest string) string {
	if tok == "" {
		return prefix + rest
	}
	return prefix + tok + ":" + rest
}

// splitList takes a list token off the front of a custom ID's remainder.
// Title IDs start with a source name, never "g<digits>:".
func splitList(rest string) (tok, remainder string) {
	head, tail, ok := strings.Cut(rest, ":")
	if ok {
		if _, isGroup := parseGroupToken(head); isGroup {
			return head, tail
		}
	}
	return "", rest
}

func defaultList(i *discordgo.InteractionCreate) list {
	return list{Scope: scopeOf(i)}
}

// memberList returns a group's list if userID is in it. deny explains why
// not otherwise.
func (b *Bot) memberList(ctx context.Context, id int64, userID string) (l list, deny string) {
	g, err := b.store.Group(ctx, id)
	if errors.Is(err, storage.ErrNoGroup) {
		return list{}, "That group no longer exists."
	} else if err != nil {
		slog.Error("load group", "err", err)
		return list{}, groupErrorMessage
	}
	if _, err := b.store.RoleIn(ctx, id, userID); errors.Is(err, storage.ErrNotMember) {
		return list{}, fmt.Sprintf("This is **%s**'s list, and you're not in that group.", escape(g.Name))
	} else if err != nil {
		slog.Error("check membership", "err", err)
		return list{}, groupErrorMessage
	}
	return list{Scope: storage.GroupScope(id), Token: groupToken(id), Name: g.Name}, ""
}

// resolveList works out which list a command uses. value is the list
// option: "default", a group ID from autocomplete, a typed group name, or
// "" for the user's active list.
func (b *Bot) resolveList(ctx context.Context, i *discordgo.InteractionCreate, value string) (list, string) {
	u := userOf(i)
	if u == nil {
		return defaultList(i), ""
	}
	value = strings.TrimSpace(value)
	switch {
	case strings.EqualFold(value, defaultListValue):
		return defaultList(i), ""
	case value != "":
		m, reply, ok := b.chooseGroup(ctx, actor{ID: u.ID}, value)
		if !ok {
			return list{}, reply.Content
		}
		return list{Scope: storage.GroupScope(m.ID), Token: groupToken(m.ID), Name: m.Name}, ""
	}

	active, err := b.store.ActiveList(ctx, u.ID)
	if err != nil {
		slog.Warn("load active list", "err", err)
		return defaultList(i), ""
	}
	id, ok := parseGroupToken(strings.Replace(active, "group:", "g", 1))
	if !ok {
		return defaultList(i), ""
	}
	l, deny := b.memberList(ctx, id, u.ID)
	if deny == "" {
		return l, ""
	}
	// The group is gone or they left: go back to the default, and say so.
	if err := b.store.SetActiveList(ctx, u.ID, ""); err != nil {
		slog.Warn("reset active list", "err", err)
	}
	l = defaultList(i)
	l.Note = "ℹ️ Your active group is gone, so you're back on " + defaultListName(i) + "."
	return l, ""
}

// clickList works out which list a button acts on, from its token, and
// checks the clicker may use it.
func (b *Bot) clickList(ctx context.Context, i *discordgo.InteractionCreate, tok string) (list, string) {
	if tok == "" {
		return defaultList(i), ""
	}
	id, ok := parseGroupToken(tok)
	if !ok {
		return list{}, "That button is broken."
	}
	return b.memberList(ctx, id, userOf(i).ID)
}

// defaultListName says what the default list is where an interaction is.
func defaultListName(i *discordgo.InteractionCreate) string {
	if i.GuildID != "" {
		return "the server's list"
	}
	return "your own list"
}

// listLabel prefixes footers and titles for a group's list.
func listLabel(l list) string {
	if !l.isGroup() {
		return ""
	}
	return "👥 " + l.Name
}

// labelEmbed puts a group's name at the start of an embed's footer.
func labelEmbed(e *discordgo.MessageEmbed, l list) *discordgo.MessageEmbed {
	label := listLabel(l)
	if label == "" {
		return e
	}
	if e.Footer == nil {
		e.Footer = &discordgo.MessageEmbedFooter{}
	}
	e.Footer.Text = truncate(label+" · "+e.Footer.Text, 2048)
	return e
}

// listOption is the list option added to commands that use a list.
func listOption() *discordgo.ApplicationCommandOption {
	return &discordgo.ApplicationCommandOption{
		Type:         discordgo.ApplicationCommandOptionString,
		Name:         "list",
		Description:  "Which list: this server's (or yours in DMs) or a group's. Defaults to your active list",
		Autocomplete: true,
	}
}

// listChoices offers the default list and the user's groups.
func (b *Bot) listChoices(ctx context.Context, i *discordgo.InteractionCreate, typed string) []*discordgo.ApplicationCommandOptionChoice {
	name := "This server's list"
	if i.GuildID == "" {
		name = "Your own list"
	}
	out := []*discordgo.ApplicationCommandOptionChoice{}
	q := normalizeQuery(typed)
	if strings.Contains(normalizeQuery(name), q) {
		out = append(out, &discordgo.ApplicationCommandOptionChoice{Name: name, Value: defaultListValue})
	}
	for _, c := range b.groupChoices(ctx, userOf(i).ID, typed) {
		if len(out) == autocompleteLimit {
			break
		}
		out = append(out, c)
	}
	return out
}

// denyEphemeral answers an interaction that hasn't been acknowledged with
// a message only the user sees.
func (b *Bot) denyEphemeral(i *discordgo.InteractionCreate, msg string) {
	err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Content: msg, Flags: discordgo.MessageFlagsEphemeral},
	})
	if err != nil {
		slog.Error("respond", "err", err)
	}
}
