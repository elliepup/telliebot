package bot

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/pick"
)

// Custom ID prefixes. Title IDs contain ':' themselves, so everything after
// the prefix is the ID.
const (
	rerollPrefix = "reroll"
	seenPrefix   = "seen:"
	savePrefix   = "save:"
	morePrefix   = "more:"
	unseenPrefix = "unseen:"   // unseen:<w|->:<id>; w = restore to watchlist
	wlRemoveID   = "wlremove:" // wlremove:<kind filter>
)

func (b *Bot) onComponent(i *discordgo.InteractionCreate) {
	id := i.MessageComponentData().CustomID

	// Buttons that act on a list carry its token; check the clicker may use
	// that list before doing anything.
	listed := func(prefix string) (list, string, bool) {
		tok, rest := splitList(strings.TrimPrefix(id, prefix))
		ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
		defer cancel()
		l, deny := b.clickList(ctx, i, tok)
		if deny != "" {
			b.denyEphemeral(i, deny)
			return list{}, "", false
		}
		return l, rest, true
	}

	switch {
	case strings.HasPrefix(id, rerollPrefix+":"):
		req, ok := parseCustomID(id)
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
		l, deny := b.clickList(ctx, i, req.List)
		cancel()
		if deny != "" {
			b.denyEphemeral(i, deny)
			return
		}
		b.respond(i, discordgo.InteractionResponseDeferredMessageUpdate, req, l, "")
	case strings.HasPrefix(id, seenPrefix):
		if l, rest, ok := listed(seenPrefix); ok {
			b.handleSeen(i, l, rest)
		}
	case strings.HasPrefix(id, savePrefix):
		if l, rest, ok := listed(savePrefix); ok {
			b.handleSave(i, l, rest)
		}
	case strings.HasPrefix(id, morePrefix):
		if l, rest, ok := listed(morePrefix); ok {
			b.handleMore(i, l, rest)
		}
	case strings.HasPrefix(id, unseenPrefix):
		if l, rest, ok := listed(unseenPrefix); ok {
			b.handleUnseen(i, l, rest)
		}
	case strings.HasPrefix(id, wlRemoveID):
		if l, rest, ok := listed(wlRemoveID); ok {
			b.handleWatchlistRemove(i, l, rest, i.MessageComponentData().Values)
		}
	case id == dmMeID:
		if l, _, ok := listed(dmMeID); ok {
			b.handleDMMe(i, l)
		}
	case strings.HasPrefix(id, unfollowSelectID):
		if l, _, ok := listed(unfollowSelectID); ok {
			b.handleUnfollowSelect(i, l, i.MessageComponentData().Values)
		}
	case strings.HasPrefix(id, votePrefix):
		b.handleBallot(i, strings.TrimPrefix(id, votePrefix))
	case strings.HasPrefix(id, voteEndPrefix):
		b.handleVoteEnd(i, strings.TrimPrefix(id, voteEndPrefix))
	case strings.HasPrefix(id, followPrefix):
		if l, rest, ok := listed(followPrefix); ok {
			b.handleFollow(i, l, rest)
		}
	case strings.HasPrefix(id, unfollowPrefix):
		if l, rest, ok := listed(unfollowPrefix); ok {
			b.handleUnfollowButton(i, l, rest)
		}
	case strings.HasPrefix(id, groupJoinPrefix), strings.HasPrefix(id, groupDeclinePrefix),
		strings.HasPrefix(id, groupDeletePrefix), id == groupCancelID:
		b.handleGroupButton(i, id)
	}
}

// buttonRow builds the buttons under a pick. With no result (an error
// message) only Reroll is shown.
func buttonRow(req request, res *pick.Result, saved bool) discordgo.ActionsRow {
	buttons := []discordgo.MessageComponent{
		discordgo.Button{
			Label:    "Reroll",
			Style:    discordgo.PrimaryButton,
			CustomID: req.customID(),
			Emoji:    &discordgo.ComponentEmoji{Name: "🔄"},
		},
	}
	if res != nil {
		buttons = append(buttons, resultButtons(*res, saved, req.List)...)
	}
	return discordgo.ActionsRow{Components: buttons}
}

// resultButtons are the buttons for a title: Seen it, Save, More like this,
// and Trailer when one is known. tok is the list they act on.
func resultButtons(res pick.Result, saved bool, tok string) []discordgo.MessageComponent {
	buttons := []discordgo.MessageComponent{
		discordgo.Button{
			Label:    "Seen it",
			Style:    discordgo.SecondaryButton,
			CustomID: withList(seenPrefix, tok, res.ID),
			Emoji:    &discordgo.ComponentEmoji{Name: "👁️"},
		},
	}
	if saved {
		buttons = append(buttons, savedButton(res.ID, tok))
	} else {
		buttons = append(buttons, discordgo.Button{
			Label:    "Save",
			Style:    discordgo.SecondaryButton,
			CustomID: withList(savePrefix, tok, res.ID),
			Emoji:    &discordgo.ComponentEmoji{Name: "⭐"},
		})
	}
	buttons = append(buttons, discordgo.Button{
		Label:    "More like this",
		Style:    discordgo.SecondaryButton,
		CustomID: withList(morePrefix, tok, res.ID),
		Emoji:    &discordgo.ComponentEmoji{Name: "✨"},
	})
	// Link buttons open the URL directly and send no interaction.
	if res.TrailerURL != "" {
		buttons = append(buttons, discordgo.Button{
			Label: "Trailer",
			Style: discordgo.LinkButton,
			URL:   res.TrailerURL,
			Emoji: &discordgo.ComponentEmoji{Name: "▶️"},
		})
	}
	return buttons
}

func savedButton(id, tok string) discordgo.Button {
	return discordgo.Button{
		Label:    "Saved",
		Style:    discordgo.SuccessButton,
		CustomID: withList(savePrefix, tok, id),
		Emoji:    &discordgo.ComponentEmoji{Name: "⭐"},
		Disabled: true,
	}
}

// markSaved returns a mapButtons func that flips the Save button for key to
// a disabled Saved, keeping any suffix (vote results label them "Save 2️⃣").
func markSaved(tok, key string) func(discordgo.Button) discordgo.Button {
	return func(btn discordgo.Button) discordgo.Button {
		if btn.CustomID != withList(savePrefix, tok, key) {
			return btn
		}
		btn.Label = strings.Replace(btn.Label, "Save", "Saved", 1)
		btn.Style = discordgo.SuccessButton
		btn.Disabled = true
		if btn.Emoji == nil {
			btn.Emoji = &discordgo.ComponentEmoji{Name: "⭐"}
		}
		return btn
	}
}

// mapButtons rebuilds message components, passing every button through fn.
// Components decoded from Discord arrive as pointers; ones we built are
// values, so both are handled.
func mapButtons(rows []discordgo.MessageComponent, fn func(discordgo.Button) discordgo.Button) []discordgo.MessageComponent {
	out := make([]discordgo.MessageComponent, 0, len(rows))
	for _, row := range rows {
		var ar discordgo.ActionsRow
		switch r := row.(type) {
		case *discordgo.ActionsRow:
			ar = *r
		case discordgo.ActionsRow:
			ar = r
		default:
			out = append(out, row)
			continue
		}
		comps := make([]discordgo.MessageComponent, 0, len(ar.Components))
		for _, c := range ar.Components {
			switch btn := c.(type) {
			case *discordgo.Button:
				comps = append(comps, fn(*btn))
			case discordgo.Button:
				comps = append(comps, fn(btn))
			default:
				comps = append(comps, c)
			}
		}
		out = append(out, discordgo.ActionsRow{Components: comps})
	}
	return out
}

// rerollRequest recovers the original request from a pick message's
// Reroll button.
func rerollRequest(msg *discordgo.Message) (request, bool) {
	if msg == nil {
		return request{}, false
	}
	var req request
	found := false
	mapButtons(msg.Components, func(btn discordgo.Button) discordgo.Button {
		if !found {
			req, found = parseCustomID(btn.CustomID)
		}
		return btn
	})
	return req, found
}

// handleSeen marks a title seen, replaces the pick with a fresh one, and
// privately offers the clicker an Undo.
func (b *Bot) handleSeen(i *discordgo.InteractionCreate, l list, key string) {
	if !b.ack(i, discordgo.InteractionResponseDeferredMessageUpdate) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
	defer cancel()

	user := userOf(i)
	wasSaved, err := b.store.MarkSeen(ctx, l.Scope, key, user.ID)
	if err != nil {
		slog.Error("mark seen", "id", key, "err", err)
		b.ephemeral(i, labelEmbed(withHint(errorEmbed("Couldn't mark that as seen."), "Try again in a sec"), l), nil)
		return
	}

	title := b.title(ctx, key)
	if req, ok := rerollRequest(i.Message); ok {
		note := fmt.Sprintf("👁️ %s marked **%s** as seen.", escape(displayName(i)), escape(title))
		b.pickAndRender(ctx, i, req, l, note)
	}

	restore := "-"
	if wasSaved {
		restore = "w"
	}
	undo := discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{
			Label:    "Undo",
			Style:    discordgo.SecondaryButton,
			CustomID: withList(unseenPrefix, l.Token, restore+":"+key),
			Emoji:    &discordgo.ComponentEmoji{Name: "↩️"},
		},
	}}
	msg := "It won't come up again."
	if wasSaved {
		msg += " It's off your watchlist too."
	}
	b.ephemeral(i, labelEmbed(successEmbed("👁️ Marked "+title+" as seen", msg), l), []discordgo.MessageComponent{undo})
}

// handleUnseen undoes a Seen it click from the ephemeral Undo button.
func (b *Bot) handleUnseen(i *discordgo.InteractionCreate, l list, rest string) {
	restore, key, ok := strings.Cut(rest, ":")
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
	defer cancel()

	scope := l.Scope
	var e *discordgo.MessageEmbed
	if err := b.store.UnmarkSeen(ctx, scope, key); err != nil {
		slog.Error("unmark seen", "id", key, "err", err)
		e = withHint(errorEmbed("Couldn't undo that."), "Try again in a sec")
	} else {
		msg := "It can come up again."
		if restore == "w" {
			if err := b.store.AddToWatchlist(ctx, scope, key, userOf(i).ID); err != nil {
				slog.Error("restore watchlist", "id", key, "err", err)
			} else {
				msg += " It's back on your watchlist too."
			}
		}
		e = successEmbed("↩️ Undid seen for "+b.title(ctx, key), msg)
	}
	b.updateEmbed(i, labelEmbed(e, l))
}

// handleSave adds a title to the watchlist and flips the button to Saved.
func (b *Bot) handleSave(i *discordgo.InteractionCreate, l list, key string) {
	if !b.ack(i, discordgo.InteractionResponseDeferredMessageUpdate) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
	defer cancel()

	if err := b.store.AddToWatchlist(ctx, l.Scope, key, userOf(i).ID); err != nil {
		slog.Error("add to watchlist", "id", key, "err", err)
		b.ephemeral(i, labelEmbed(withHint(errorEmbed("Couldn't save that."), "Try again in a sec"), l), nil)
		return
	}

	comps := mapButtons(i.Message.Components, markSaved(l.Token, key))
	if _, err := b.s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Components: &comps}); err != nil {
		slog.Error("mark saved", "err", err)
	}
}

// title returns a cached title's name, falling back to its ID.
func (b *Bot) title(ctx context.Context, key string) string {
	if r, ok, err := b.store.Item(ctx, key); err == nil && ok {
		return r.Title
	}
	return key
}

// ephemeral sends a follow-up only the clicking user can see.
func (b *Bot) ephemeral(i *discordgo.InteractionCreate, e *discordgo.MessageEmbed, components []discordgo.MessageComponent) {
	_, err := b.s.FollowupMessageCreate(i.Interaction, true, &discordgo.WebhookParams{
		Embeds:     embeds(e),
		Flags:      discordgo.MessageFlagsEphemeral,
		Components: components,
	})
	if err != nil {
		slog.Error("send ephemeral follow-up", "err", err)
	}
}
