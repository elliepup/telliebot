package bot

import (
	"log/slog"
	"strings"

	"github.com/bwmarrin/discordgo"
)

// Reply colors. Each is mid-tone so it reads on both light and dark themes.
const (
	colorSuccess = 0x57f287 // green
	colorInfo    = 0x5865f2 // blurple, like /schedule
	colorWarn    = 0xf0b232 // amber
	colorError   = 0xed4245 // red
)

// Discord's embed limits.
const (
	maxEmbedTitle  = 256
	maxFieldValue  = 1024
	maxFooterText  = 2048
	maxEmbedFields = 25
	maxEmbedTotal  = 6000
)

// footerSep joins the parts of every footer.
const footerSep = " · "

func styledEmbed(color int, title, body string) *discordgo.MessageEmbed {
	return &discordgo.MessageEmbed{Title: truncate(title, maxEmbedTitle), Description: body, Color: color}
}

// successEmbed is for things that worked: "Made Family", "Following Frieren".
func successEmbed(title, body string) *discordgo.MessageEmbed {
	return styledEmbed(colorSuccess, title, body)
}

// infoEmbed is for settings, member lists and other things to read.
func infoEmbed(title, body string) *discordgo.MessageEmbed {
	return styledEmbed(colorInfo, title, body)
}

// warnEmbed is for confirmations and limits.
func warnEmbed(title, body string) *discordgo.MessageEmbed {
	return styledEmbed(colorWarn, title, body)
}

// errorEmbed is for failures and refusals.
func errorEmbed(body string) *discordgo.MessageEmbed {
	return styledEmbed(colorError, "", body)
}

// addFooter appends parts to an embed's footer.
func addFooter(e *discordgo.MessageEmbed, parts ...string) *discordgo.MessageEmbed {
	var all []string
	if e.Footer != nil && e.Footer.Text != "" {
		all = append(all, e.Footer.Text)
	}
	for _, p := range parts {
		if p != "" {
			all = append(all, p)
		}
	}
	if len(all) == 0 {
		return e
	}
	if e.Footer == nil {
		e.Footer = &discordgo.MessageEmbedFooter{}
	}
	e.Footer.Text = truncate(strings.Join(all, footerSep), maxFooterText)
	return e
}

// withHint adds a suggestion of what to try next to the footer.
func withHint(e *discordgo.MessageEmbed, hint string) *discordgo.MessageEmbed {
	if hint == "" {
		return e
	}
	return addFooter(e, "💡 "+hint)
}

// groupLabel is how a group is named in footers and titles.
func groupLabel(name string) string { return "👥 " + name }

// labelFooter puts a label at the start of an embed's footer, unless it
// is already there.
func labelFooter(e *discordgo.MessageEmbed, label string) *discordgo.MessageEmbed {
	if label == "" {
		return e
	}
	if e.Footer == nil || e.Footer.Text == "" {
		e.Footer = &discordgo.MessageEmbedFooter{Text: truncate(label, maxFooterText)}
		return e
	}
	if strings.HasPrefix(e.Footer.Text, label) {
		return e
	}
	e.Footer.Text = truncate(label+footerSep+e.Footer.Text, maxFooterText)
	return e
}

func field(name, value string, inline bool) *discordgo.MessageEmbedField {
	return &discordgo.MessageEmbedField{Name: name, Value: truncate(value, maxFieldValue), Inline: inline}
}

// listFields puts lines into fields named name, starting a new field
// (with a blank name) whenever one would pass Discord's 1024-character
// limit, so a long list is never cut.
func listFields(name string, lines []string) []*discordgo.MessageEmbedField {
	var out []*discordgo.MessageEmbedField
	var cur []string
	size := 0
	flush := func() {
		if len(cur) == 0 {
			return
		}
		n := name
		if len(out) > 0 {
			n = "​" // a zero-width space: Discord needs a name
		}
		out = append(out, &discordgo.MessageEmbedField{Name: n, Value: strings.Join(cur, "\n")})
		cur, size = nil, 0
	}
	for _, l := range lines {
		l = truncate(l, maxFieldValue)
		if size+len(l)+1 > maxFieldValue {
			flush()
		}
		cur = append(cur, l)
		size += len(l) + 1
	}
	flush()
	return out
}

// setField changes the value of the field called name, if there is one.
func setField(e *discordgo.MessageEmbed, name, value string) {
	for _, f := range e.Fields {
		if f.Name == name {
			f.Value = truncate(value, maxFieldValue)
		}
	}
}

// restyle copies a card for a new state: new color, title and description,
// without the fields named in drop. With no card (a message from before
// cards), it starts a new one.
func restyle(card *discordgo.MessageEmbed, color int, title, body string, drop ...string) *discordgo.MessageEmbed {
	if card == nil {
		return styledEmbed(color, title, body)
	}
	e := *card
	e.Color, e.Title, e.Description = color, truncate(title, maxEmbedTitle), body
	e.Fields = nil
	for _, f := range card.Fields {
		dropped := false
		for _, d := range drop {
			dropped = dropped || f.Name == d
		}
		if !dropped {
			c := *f
			e.Fields = append(e.Fields, &c)
		}
	}
	if card.Footer != nil {
		ft := *card.Footer
		e.Footer = &ft
	}
	return &e
}

// embedSize counts the characters Discord counts toward its 6000 limit.
func embedSize(e *discordgo.MessageEmbed) int {
	n := len([]rune(e.Title)) + len([]rune(e.Description))
	for _, f := range e.Fields {
		n += len([]rune(f.Name)) + len([]rune(f.Value))
	}
	if e.Footer != nil {
		n += len([]rune(e.Footer.Text))
	}
	if e.Author != nil {
		n += len([]rune(e.Author.Name))
	}
	return n
}

// embeds wraps one embed for a message, or none for nil.
func embeds(e *discordgo.MessageEmbed) []*discordgo.MessageEmbed {
	if e == nil {
		return []*discordgo.MessageEmbed{}
	}
	return []*discordgo.MessageEmbed{e}
}

// replyEmbed answers an unacknowledged interaction with an embed only the
// user sees.
func (b *Bot) replyEmbed(i *discordgo.InteractionCreate, e *discordgo.MessageEmbed) {
	err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Embeds: embeds(e), Flags: discordgo.MessageFlagsEphemeral},
	})
	if err != nil {
		slog.Error("respond", "err", err)
	}
}

// updateEmbed answers a component click by replacing the message it's on
// with an embed and no buttons.
func (b *Bot) updateEmbed(i *discordgo.InteractionCreate, e *discordgo.MessageEmbed) {
	err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseUpdateMessage,
		Data: &discordgo.InteractionResponseData{
			Content: "", Embeds: embeds(e), Components: []discordgo.MessageComponent{},
		},
	})
	if err != nil {
		slog.Error("update message", "err", err)
	}
}
