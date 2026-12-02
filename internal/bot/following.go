package bot

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/pick"
)

// unfollowSelectID is the /following Unfollow dropdown:
// unfollowsel:[<list token>:]
const unfollowSelectID = "unfollowsel:"

// handleFollowing shows the titles the user follows on a list. Only they
// see it.
func (b *Bot) handleFollowing(i *discordgo.InteractionCreate, l list) {
	if !b.ackEphemeral(i) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
	defer cancel()
	b.renderFollowing(ctx, i, l, l.Note)
}

// handleUnfollowSelect unfollows the titles chosen in the dropdown, then
// redraws the list in place.
func (b *Bot) handleUnfollowSelect(i *discordgo.InteractionCreate, l list, keys []string) {
	if !b.ack(i, discordgo.InteractionResponseDeferredMessageUpdate) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
	defer cancel()

	var removed []string
	for _, k := range keys {
		ok, err := b.store.Unfollow(ctx, l.Scope, k, userOf(i).ID)
		if err != nil {
			slog.Error("unfollow", "id", k, "err", err)
			continue
		}
		if ok {
			removed = append(removed, "**"+escape(b.title(ctx, k))+"**")
		}
	}
	note := ""
	if len(removed) > 0 {
		note = "🔕 Unfollowed " + strings.Join(removed, ", ") + "."
	}
	b.renderFollowing(ctx, i, l, note)
}

func (b *Bot) renderFollowing(ctx context.Context, i *discordgo.InteractionCreate, l list, note string) {
	now := b.now()
	follows, err := b.store.Followed(ctx, l.Scope, userOf(i).ID)
	var next map[string]pick.Episode
	if err == nil {
		next, err = b.nextEpisodes(ctx, l.Scope, now)
	}
	var e *discordgo.MessageEmbed
	var comps []discordgo.MessageComponent
	if err != nil {
		slog.Error("load follows", "err", err)
		e = labelEmbed(withHint(errorEmbed("Couldn't load what you follow."), "Try again in a sec"), l)
	} else {
		e, comps = followingView(follows, next, l)
	}
	if comps == nil {
		comps = []discordgo.MessageComponent{}
	}
	edit := &discordgo.WebhookEdit{Content: &note, Embeds: &[]*discordgo.MessageEmbed{e}, Components: &comps}
	if _, err := b.s.InteractionResponseEdit(i.Interaction, edit); err != nil {
		slog.Error("render follows", "err", err)
	}
}

// nextEpisodes returns the soonest unaired episode of each title followed
// in scope, where one is known.
func (b *Bot) nextEpisodes(ctx context.Context, scope string, now time.Time) (map[string]pick.Episode, error) {
	eps, err := b.store.Schedule(ctx, scope, now.Add(-24*time.Hour), now.Add(365*24*time.Hour))
	if err != nil {
		return nil, err
	}
	out := map[string]pick.Episode{}
	for _, s := range eps { // soonest first
		if _, ok := out[s.Item.ID]; !ok && upcoming(s.Episode, now) {
			out[s.Item.ID] = s.Episode
		}
	}
	return out, nil
}

// followingView builds the /following card and its Unfollow dropdown.
// Titles with a next episode come first, soonest first; the rest follow
// by name.
func followingView(follows []pick.Result, next map[string]pick.Episode, l list) (*discordgo.MessageEmbed, []discordgo.MessageComponent) {
	title := "🔔 You're following"
	if l.isGroup() {
		title = "🔔 You're following in " + l.Name
	}
	if len(follows) == 0 {
		e := infoEmbed(title, "Nothing yet.")
		return labelEmbed(withHint(e, "Hit 🔔 Follow on a show or anime pick, or use /follow"), l), nil
	}

	sorted := append([]pick.Result(nil), follows...)
	sort.SliceStable(sorted, func(a, c int) bool {
		ea, okA := next[sorted[a].ID]
		ec, okC := next[sorted[c].ID]
		if okA != okC {
			return okA
		}
		if okA && !ea.AirsAt.Equal(ec.AirsAt) {
			return ea.AirsAt.Before(ec.AirsAt)
		}
		return false // Followed already sorts by name
	})

	var lines []string
	shown, length := 0, 0
	for _, r := range sorted {
		if shown == autocompleteLimit { // the dropdown's limit
			break
		}
		name := "**" + escape(truncate(r.Title, 80)) + "**"
		if r.URL != "" {
			name = "[" + name + "](" + r.URL + ")"
		}
		when := "no date yet"
		if ep, ok := next[r.ID]; ok {
			when = episodeSoon(ep)
		}
		line := name + " · " + when
		if length+len(line)+1 > maxDescription {
			break
		}
		lines = append(lines, line)
		length += len(line) + 1
		shown++
	}

	e := infoEmbed(title, strings.Join(lines, "\n"))
	count := plural(len(follows), "title")
	if shown < len(follows) {
		count = fmt.Sprintf("Showing %d of %d titles", shown, len(follows))
	}
	addFooter(e, count, "Times are in your time zone")

	options := make([]discordgo.SelectMenuOption, 0, shown)
	for _, r := range sorted[:shown] {
		options = append(options, discordgo.SelectMenuOption{
			Label:       truncate(r.Title, 100),
			Value:       r.ID,
			Description: r.Kind.Label(),
		})
	}
	one := 1
	menu := discordgo.SelectMenu{
		MenuType:    discordgo.StringSelectMenu,
		CustomID:    withList(unfollowSelectID, l.Token, ""),
		Placeholder: "🔕 Unfollow…",
		MinValues:   &one,
		MaxValues:   len(options),
		Options:     options,
	}
	return labelEmbed(e, l), []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{menu}}}
}

// episodeSoon is a short "when" for a list line: the episode and a
// relative time, or its date if it only has one.
func episodeSoon(e pick.Episode) string {
	if e.DateOnly {
		return episodeWhen(e, time.UTC)
	}
	return fmt.Sprintf("%s <t:%d:R>", e.Label(), e.AirsAt.Unix())
}
