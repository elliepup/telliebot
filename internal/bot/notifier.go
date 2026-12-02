package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/pick"
	"github.com/elliepup/telliebot/internal/storage"
)

const (
	// tickEvery is how often the notifier wakes to send what's due.
	tickEvery = time.Minute
	// refreshEvery is how often a followed title's schedule is re-fetched.
	// Air dates move, and TMDB only ever knows the next episode.
	refreshEvery = 6 * time.Hour
	// refreshBatch caps schedule lookups per tick. AniList allows about 30
	// requests a minute, and picks share that.
	refreshBatch = 5
	// lateLimit is how late an announcement can still go out, after
	// downtime. Older ones are skipped rather than pinging people about an
	// episode from yesterday.
	lateLimit = 6 * time.Hour
	// dateOnlyHour is when, in a scope's time zone, an episode that only has
	// an air date (TMDB) is announced.
	dateOnlyHour = 12
	// endGrace keeps a finished title followed until its last episode has
	// had time to be announced everywhere.
	endGrace = 2 * 24 * time.Hour
)

// messenger is the part of the Discord session the notifier uses, so tests
// can capture messages.
type messenger interface {
	ChannelMessageSendComplex(channelID string, data *discordgo.MessageSend, options ...discordgo.RequestOption) (*discordgo.Message, error)
	UserChannelCreate(recipientID string, options ...discordgo.RequestOption) (*discordgo.Channel, error)
}

// runNotifier refreshes schedules and sends due announcements until ctx is
// done.
func (b *Bot) runNotifier(ctx context.Context) {
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	lastPrune := time.Time{}
	for {
		b.refreshStale(ctx)
		b.announceDue(ctx)
		if now := b.now(); now.Sub(lastPrune) > 24*time.Hour {
			if err := b.store.PruneAnnounced(ctx); err != nil {
				slog.Warn("prune announcements", "err", err)
			}
			lastPrune = now
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// refreshStale re-fetches the schedules of a few titles that are due.
func (b *Bot) refreshStale(ctx context.Context) {
	keys, err := b.store.StaleFollowed(ctx, b.now().Add(-refreshEvery), refreshBatch)
	if err != nil {
		slog.Warn("list stale follows", "err", err)
		return
	}
	for _, key := range keys {
		if ctx.Err() != nil {
			return
		}
		_, err := b.refresh(ctx, key)
		var rl *pick.RateLimitError
		if errors.As(err, &rl) {
			slog.Info("rate-limited refreshing schedules; trying again next tick", "source", rl.Source)
			return
		}
		if err != nil {
			slog.Warn("refresh schedule", "id", key, "err", err)
			// Back off until the next refresh round, so titles that keep
			// failing don't hold up the rest of the queue.
			if err := b.store.TouchTracked(ctx, key, b.now()); err != nil {
				slog.Warn("record failed refresh", "id", key, "err", err)
			}
		}
	}
}

// refresh fetches and stores a title's schedule. When the title has ended
// and its last episode is safely past, its follows are dropped and every
// scope that followed it is told.
func (b *Bot) refresh(ctx context.Context, key string) (pick.Airing, error) {
	src, ok := b.airingSource(key)
	if !ok {
		return pick.Airing{}, errUnavailable
	}
	rctx, cancel := context.WithTimeout(ctx, pickTimeout)
	a, err := src.Airing(rctx, key)
	cancel()
	if errors.Is(err, pick.ErrNoResults) {
		a, err = pick.Airing{Ended: true}, nil // gone from the source
	}
	if err != nil {
		return a, err
	}
	if err := b.store.SaveAiring(ctx, key, a, b.now()); err != nil {
		return a, err
	}
	if a.Ended {
		b.maybeEnd(ctx, key)
	}
	return a, nil
}

func (b *Bot) airingSource(key string) (pick.AiringSource, bool) {
	kind, ok := kindOfID(key)
	if !ok {
		return nil, false
	}
	src, ok := b.sources[kind].(pick.AiringSource)
	return src, ok
}

// maybeEnd unfollows a finished title everywhere, once its last episode
// is more than endGrace ago.
func (b *Bot) maybeEnd(ctx context.Context, key string) {
	last, err := b.store.LastEpisode(ctx, key)
	if err != nil {
		slog.Warn("last episode", "id", key, "err", err)
		return
	}
	if !last.IsZero() && b.now().Sub(last) < endGrace {
		return
	}
	title := b.title(ctx, key)
	// Group followers are told one by one, so note who they are before the
	// follows go.
	followers, err := b.store.FollowersByScope(ctx, key)
	if err != nil {
		slog.Warn("followers", "id", key, "err", err)
		return
	}
	scopes, err := b.store.DropFollows(ctx, key)
	if err != nil {
		slog.Warn("drop follows", "id", key, "err", err)
		return
	}
	slog.Info("title ended; unfollowed", "id", key, "scopes", len(scopes))
	msg := fmt.Sprintf("🏁 **%s** has finished airing, so it's no longer followed here.", escape(title))
	for _, sc := range scopes {
		if name, ok := b.groupName(ctx, sc); ok {
			gmsg := fmt.Sprintf("🏁 **%s** has finished airing, so it's no longer followed in **%s**.", escape(title), escape(name))
			for _, u := range followers[sc] {
				b.dm(u, &discordgo.MessageSend{Content: gmsg, AllowedMentions: &discordgo.MessageAllowedMentions{}})
			}
			continue
		}
		b.post(ctx, sc, &discordgo.MessageSend{Content: msg, AllowedMentions: &discordgo.MessageAllowedMentions{}})
	}
}

// groupName returns the group's name if scope is a group's.
func (b *Bot) groupName(ctx context.Context, scope string) (string, bool) {
	s, ok := strings.CutPrefix(scope, "group:")
	if !ok {
		return "", false
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return "", false
	}
	g, err := b.store.Group(ctx, id)
	if err != nil {
		return "a group", true
	}
	return g.Name, true
}

// dm sends a message to a user's DMs. Failures are logged and returned.
func (b *Bot) dm(userID string, msg *discordgo.MessageSend) error {
	ch, err := b.msg.UserChannelCreate(userID)
	if err != nil {
		slog.Warn("open DM", "user", userID, "err", err)
		return err
	}
	if _, err := b.msg.ChannelMessageSendComplex(ch.ID, msg); err != nil {
		// Usually DMs closed to the bot.
		slog.Warn("send DM", "user", userID, "err", err)
		return err
	}
	return nil
}

// announceDue sends every announcement whose time has come.
func (b *Bot) announceDue(ctx context.Context) {
	now := b.now()
	// Date-only episodes are due at noon local, which is up to a day either
	// side of midnight UTC, so look a little wider and check each one.
	due, err := b.store.Unannounced(ctx, now.Add(-lateLimit-36*time.Hour), now.Add(36*time.Hour))
	if err != nil {
		slog.Warn("list unannounced episodes", "err", err)
		return
	}
	zones := map[string]*time.Location{}
	for _, d := range due {
		loc, ok := zones[d.Scope]
		if !ok {
			loc = b.location(ctx, d.Scope)
			zones[d.Scope] = loc
		}
		at := dueTime(d.Episode, loc)
		if at.After(now) {
			continue
		}
		// Claim it first: a failed send is logged and dropped, never repeated.
		first, err := b.store.MarkAnnounced(ctx, d.Scope, d.Item.ID, d.Episode)
		if err != nil {
			slog.Warn("mark announced", "err", err)
			continue
		}
		if !first {
			continue
		}
		if now.Sub(at) > lateLimit {
			slog.Info("skipping late announcement", "scope", d.Scope, "id", d.Item.ID, "episode", d.Episode.Label())
			continue
		}
		if at.Before(d.Since) {
			continue // it aired before anyone here followed it
		}
		b.announce(ctx, d)
	}
}

// dueTime is when an episode is announced: its air time, or noon local on
// its air date when only the date is known.
func dueTime(e pick.Episode, loc *time.Location) time.Time {
	if !e.DateOnly {
		return e.AirsAt
	}
	y, m, d := e.AirsAt.UTC().Date()
	return time.Date(y, m, d, dateOnlyHour, 0, 0, 0, loc)
}

// location returns a scope's time zone, defaulting to UTC.
func (b *Bot) location(ctx context.Context, scope string) *time.Location {
	st, err := b.store.Settings(ctx, scope)
	if err != nil {
		slog.Warn("load settings", "scope", scope, "err", err)
		return time.UTC
	}
	return loadLocation(st.Timezone)
}

func loadLocation(tz string) *time.Location {
	if tz == "" {
		return time.UTC
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.UTC
	}
	return loc
}

// announce tells a scope's followers about a new episode. Each follower
// gets a DM, a mention in the notification channel, or both, by their
// setting. Mentions are batched into as few channel messages as Discord
// allows. A server follower whose DM fails is mentioned instead.
func (b *Bot) announce(ctx context.Context, d storage.Scheduled) {
	followers, err := b.store.Followers(ctx, d.Scope, d.Item.ID)
	if err != nil || len(followers) == 0 {
		return
	}
	embed := []*discordgo.MessageEmbed{episodeEmbed(d.Item, d.Episode)}
	if !storage.IsGuildScope(d.Scope) && !isGroupScope(d.Scope) {
		// Someone's own list, from DMs.
		b.post(ctx, d.Scope, &discordgo.MessageSend{Embeds: embed, AllowedMentions: &discordgo.MessageAllowedMentions{}})
		return
	}

	prefs, err := b.store.NotifyPrefs(ctx, d.Scope)
	if err != nil {
		slog.Warn("load notify prefs; using defaults", "scope", d.Scope, "err", err)
	}
	channelID := ""
	if storage.IsGuildScope(d.Scope) {
		st, err := b.store.Settings(ctx, d.Scope)
		if err != nil {
			slog.Warn("load settings", "scope", d.Scope, "err", err)
		}
		channelID = st.Channel()
	}

	var mention []string
	dmed := map[string]bool{}
	label := b.scopeLabel(ctx, d.Scope)
	for _, u := range followers {
		dm, ping := delivery(d.Scope, prefs[u], channelID != "")
		if dm {
			err := b.dm(u, &discordgo.MessageSend{
				Content:         label,
				Embeds:          embed,
				AllowedMentions: &discordgo.MessageAllowedMentions{},
			})
			dmed[u] = err == nil
			if err != nil {
				if cannotDM(err) {
					if err := b.store.MarkDMFailed(ctx, u, d.Scope); err != nil {
						slog.Warn("record DM failure", "err", err)
					}
				}
				// Don't lose the episode: ping them in the channel instead.
				ping = ping || channelID != ""
			}
		}
		if ping {
			mention = append(mention, u)
		}
	}
	if len(mention) == 0 {
		return
	}

	// Discord allows 100 mentioned users and 2000 characters per message,
	// so big follower lists are pinged across several messages. If the
	// channel turns out to be gone or locked, everyone not yet pinged gets
	// a DM instead, so the episode isn't lost.
	channelBroken := false
	for k, batch := range batches(mention, mentionBatch) {
		if !channelBroken {
			mentions := make([]string, len(batch))
			for n, u := range batch {
				mentions[n] = "<@" + u + ">"
			}
			msg := &discordgo.MessageSend{
				Content:         strings.Join(mentions, " "),
				AllowedMentions: &discordgo.MessageAllowedMentions{Users: batch},
			}
			if k == 0 {
				msg.Embeds = embed
			}
			_, channelBroken = channelFailure(b.post(ctx, d.Scope, msg))
			if !channelBroken {
				continue
			}
		}
		for _, u := range batch {
			if !dmed[u] {
				b.dm(u, &discordgo.MessageSend{Content: label, Embeds: embed, AllowedMentions: &discordgo.MessageAllowedMentions{}})
			}
		}
	}
}

// mentionBatch keeps a message of mentions well under Discord's limits
// (user IDs are up to 20 digits, so each mention is at most 24 characters).
const mentionBatch = 50

func batches(ids []string, size int) [][]string {
	var out [][]string
	for len(ids) > size {
		out = append(out, ids[:size])
		ids = ids[size:]
	}
	return append(out, ids)
}

// post sends a message to a scope: the server's notification channel, or a
// DM for a user scope. When posting in a server's channel fails for good,
// that's recorded, so alerts go by DM until it's fixed; a post that works
// clears it.
func (b *Bot) post(ctx context.Context, scope string, msg *discordgo.MessageSend) error {
	channelID := ""
	guild := storage.IsGuildScope(scope)
	switch {
	case guild:
		st, err := b.store.Settings(ctx, scope)
		if err != nil {
			slog.Warn("load settings", "scope", scope, "err", err)
			return err
		}
		channelID = st.Channel()
	case strings.HasPrefix(scope, "user:"):
		ch, err := b.msg.UserChannelCreate(strings.TrimPrefix(scope, "user:"))
		if err != nil {
			slog.Warn("open DM", "scope", scope, "err", err)
			return err
		}
		channelID = ch.ID
	}
	if channelID == "" {
		slog.Warn("no channel to post to", "scope", scope)
		return errNoChannel
	}
	_, err := b.msg.ChannelMessageSendComplex(channelID, msg)
	if err != nil {
		// Usually a deleted channel, missing permissions, or closed DMs.
		slog.Warn("post notification", "scope", scope, "channel", channelID, "err", err)
		if reason, ok := channelFailure(err); ok && guild {
			if err := b.store.MarkChannelFailed(ctx, scope, channelID, reason, b.now()); err != nil {
				slog.Warn("record channel failure", "err", err)
			}
		}
		return err
	}
	if guild {
		if err := b.store.ClearChannelFailure(ctx, scope); err != nil {
			slog.Warn("clear channel failure", "err", err)
		}
	}
	return nil
}

// episodeEmbed is the card for a new episode.
func episodeEmbed(r pick.Result, e pick.Episode) *discordgo.MessageEmbed {
	color := r.Color
	if color == 0 {
		color = defaultColors[r.Kind]
	}
	headline := e.Label() + " just aired"
	if e.DateOnly {
		headline = e.Label() + " is out today"
	}
	var desc []string
	if e.Name != "" {
		desc = append(desc, "*"+escape(e.Name)+"*")
	}
	if !e.DateOnly {
		desc = append(desc, fmt.Sprintf("Aired <t:%d:t>", e.AirsAt.Unix()))
	}
	em := &discordgo.MessageEmbed{
		Author:      &discordgo.MessageEmbedAuthor{Name: "📺 New episode"},
		Title:       truncate(r.Title+" · "+headline, 256),
		URL:         r.URL,
		Description: strings.Join(desc, "\n"),
		Color:       color,
		Footer:      &discordgo.MessageEmbedFooter{Text: "🔔 Following · /unfollow to stop"},
	}
	if r.ImageURL != "" {
		em.Thumbnail = &discordgo.MessageEmbedThumbnail{URL: r.ImageURL}
	}
	return em
}
