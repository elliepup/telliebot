package bot

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/pick"
	"github.com/elliepup/telliebot/internal/storage"
)

const (
	followPrefix   = "follow:"
	unfollowPrefix = "unfollow:"
	// scheduleDays is how far ahead /schedule looks.
	scheduleDays = 7
	// autocompleteLimit is Discord's cap on autocomplete choices.
	autocompleteLimit = 25
)

// followRow is the extra row under a pick of an ongoing series. It's a row
// of its own because the main row can already be full.
func followRow(res pick.Result, tok string) discordgo.ActionsRow {
	return discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{
			Label:    "Follow new episodes",
			Style:    discordgo.SecondaryButton,
			CustomID: withList(followPrefix, tok, res.ID),
			Emoji:    &discordgo.ComponentEmoji{Name: "🔔"},
		},
	}}
}

// pickComponents builds every row under a pick.
func pickComponents(req request, res *pick.Result, saved bool) []discordgo.MessageComponent {
	rows := []discordgo.MessageComponent{buttonRow(req, res, saved)}
	if res != nil && res.Ongoing {
		rows = append(rows, followRow(*res, req.List))
	}
	return rows
}

// ackEphemeral acknowledges an interaction with a "thinking…" reply only
// the user can see, to be filled in with InteractionResponseEdit.
func (b *Bot) ackEphemeral(i *discordgo.InteractionCreate) bool {
	err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseDeferredChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Flags: discordgo.MessageFlagsEphemeral},
	})
	if err != nil {
		slog.Error("ack interaction", "err", err)
		return false
	}
	return true
}

// reply fills in an acknowledged interaction's response with an embed.
func (b *Bot) reply(i *discordgo.InteractionCreate, e *discordgo.MessageEmbed, components []discordgo.MessageComponent) {
	if components == nil {
		components = []discordgo.MessageComponent{}
	}
	content, es := "", embeds(e)
	edit := &discordgo.WebhookEdit{Content: &content, Embeds: &es, Components: &components}
	if _, err := b.s.InteractionResponseEdit(i.Interaction, edit); err != nil {
		slog.Error("edit interaction response", "err", err)
	}
}

// handleFollow follows a title for the user, from the 🔔 button or /follow.
func (b *Bot) handleFollow(i *discordgo.InteractionCreate, l list, key string) {
	if !b.ackEphemeral(i) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
	defer cancel()
	e, comps := b.follow(ctx, i, l, key)
	b.reply(i, labelEmbed(e, l), comps)
}

func (b *Bot) follow(ctx context.Context, i *discordgo.InteractionCreate, l list, key string) (*discordgo.MessageEmbed, []discordgo.MessageComponent) {
	if _, ok := b.airingSource(key); !ok {
		return withHint(errorEmbed("Only shows and anime can be followed."), "Pick one from the list as you type"), nil
	}
	item, err := b.item(ctx, key)
	if err != nil {
		slog.Warn("look up title to follow", "id", key, "err", err)
		return lookupErrorEmbed(err), nil
	}

	// Look the schedule up now, unless it's fresh, so the reply can say when
	// the next episode is and a finished show isn't followed.
	checked, ended, err := b.store.Tracking(ctx, key)
	if err != nil {
		slog.Warn("tracking", "id", key, "err", err)
	}
	if b.now().Sub(checked) > refreshEvery {
		a, err := b.refresh(ctx, key)
		if err != nil {
			// Follow anyway; the notifier will retry the lookup.
			slog.Warn("look up schedule", "id", key, "err", err)
		} else {
			ended = a.Ended && len(a.Upcoming) == 0
		}
	}
	if ended {
		return warnEmbed("", fmt.Sprintf("**%s** has finished airing, so there's nothing to follow.", escape(item.Title))), nil
	}

	scope, user := l.Scope, userOf(i)
	added, err := b.store.Follow(ctx, scope, key, user.ID)
	if err != nil {
		slog.Error("follow", "id", key, "err", err)
		return withHint(errorEmbed("Couldn't follow that."), "Try again in a sec"), nil
	}

	// Group pings go by DM, since a group's members can be anywhere.
	where, offerDM := "By DM", false
	if l.isGroup() || i.GuildID != "" {
		// Only default to this channel if the bot can post here. Groups
		// choose their channel with /group settings.
		if !l.isGroup() && missingPerms(i.AppPermissions) == nil {
			if set, err := b.store.SetChannelIfUnset(ctx, scope, i.ChannelID); err != nil {
				slog.Warn("set default channel", "err", err)
			} else if set {
				slog.Info("notification channel defaulted", "scope", scope, "channel", i.ChannelID)
			}
		}
		st, err := b.store.Settings(ctx, scope)
		if err != nil {
			slog.Warn("load settings", "err", err)
		}
		p, err := b.store.NotifyPref(ctx, user.ID, scope)
		if err != nil {
			slog.Warn("load notify pref", "err", err)
		}
		dm, mention := delivery(scope, p, st.Channel() != "")
		if mention && l.isGroup() && !b.inServer(st.ChannelGuild, user.ID) {
			dm, mention = true, false
		}
		where = describeDelivery(dm, mention, st.Channel())
		offerDM = !dm && !l.isGroup() // the button is for the server's list
	}

	e := successEmbed("🔔 Following "+item.Title, "You'll be pinged when new episodes air.")
	if !added {
		e = infoEmbed("🔔 Already following "+item.Title, "You were already getting pings for this one.")
	}
	e.URL = item.URL
	if item.ImageURL != "" {
		e.Thumbnail = &discordgo.MessageEmbedThumbnail{URL: item.ImageURL}
	}
	next := "No date yet. I'll keep checking."
	if ep, ok := b.nextEpisode(ctx, scope, key); ok {
		next = episodeWhen(ep, b.location(ctx, scope))
	}
	e.Fields = []*discordgo.MessageEmbedField{
		field("Next up", next, false),
		field("Pings", where, false),
	}
	unfollow := discordgo.ActionsRow{Components: []discordgo.MessageComponent{
		discordgo.Button{
			Label:    "Unfollow",
			Style:    discordgo.SecondaryButton,
			CustomID: withList(unfollowPrefix, l.Token, key),
			Emoji:    &discordgo.ComponentEmoji{Name: "🔕"},
		},
	}}
	if offerDM {
		unfollow.Components = append(unfollow.Components, dmMeButton())
	}
	return e, []discordgo.MessageComponent{unfollow}
}

// nextEpisode returns the soonest unaired episode of a title, if known.
func (b *Bot) nextEpisode(ctx context.Context, scope, key string) (pick.Episode, bool) {
	now := b.now()
	eps, err := b.store.Schedule(ctx, scope, now.Add(-24*time.Hour), now.Add(365*24*time.Hour))
	if err != nil {
		slog.Warn("load schedule", "err", err)
		return pick.Episode{}, false
	}
	for _, e := range eps {
		if e.Item.ID == key && upcoming(e.Episode, now) {
			return e.Episode, true
		}
	}
	return pick.Episode{}, false
}

// upcoming reports whether an episode is still to air: in the future, or
// for a date-only episode, today or later (UTC).
func upcoming(e pick.Episode, now time.Time) bool {
	if e.DateOnly {
		return !e.AirsAt.Before(now.UTC().Truncate(24 * time.Hour))
	}
	return e.AirsAt.After(now)
}

// episodeWhen describes when an episode airs. Discord renders <t:…>
// timestamps in each viewer's own time zone. A date-only episode is shown
// as a date, using noon UTC so the date doesn't shift for most viewers.
func episodeWhen(e pick.Episode, loc *time.Location) string {
	if e.DateOnly {
		y, m, d := e.AirsAt.UTC().Date()
		noon := time.Date(y, m, d, 12, 0, 0, 0, time.UTC)
		return fmt.Sprintf("%s on <t:%d:D>", e.Label(), noon.Unix())
	}
	return fmt.Sprintf("%s <t:%d:F> (<t:%d:R>)", e.Label(), e.AirsAt.Unix(), e.AirsAt.Unix())
}

// handleUnfollowButton unfollows from the button under a follow reply.
func (b *Bot) handleUnfollowButton(i *discordgo.InteractionCreate, l list, key string) {
	ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
	defer cancel()
	b.updateEmbed(i, labelEmbed(b.unfollow(ctx, i, l, key), l))
}

// handleUnfollowCommand runs /unfollow.
func (b *Bot) handleUnfollowCommand(i *discordgo.InteractionCreate, l list, key string) {
	if !b.ackEphemeral(i) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
	defer cancel()
	b.reply(i, labelEmbed(b.unfollow(ctx, i, l, key), l), nil)
}

func (b *Bot) unfollow(ctx context.Context, i *discordgo.InteractionCreate, l list, key string) *discordgo.MessageEmbed {
	removed, err := b.store.Unfollow(ctx, l.Scope, key, userOf(i).ID)
	if err != nil {
		slog.Error("unfollow", "id", key, "err", err)
		return withHint(errorEmbed("Couldn't unfollow that."), "Try again in a sec")
	}
	if !removed {
		return withHint(errorEmbed("You weren't following that here."), "/unfollow suggests the titles you follow")
	}
	return successEmbed("🔕 Unfollowed "+b.title(ctx, key), "No more pings for this one.")
}

// handleSchedule shows what's airing this week among titles followed here.
func (b *Bot) handleSchedule(i *discordgo.InteractionCreate, l list) {
	if !b.ack(i, discordgo.InteractionResponseDeferredChannelMessageWithSource) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
	defer cancel()

	scope, now := l.Scope, b.now()
	followed, err := b.store.Followed(ctx, scope, "")
	var eps []storage.Scheduled
	if err == nil {
		eps, err = b.store.Schedule(ctx, scope, now.Add(-24*time.Hour), now.Add(scheduleDays*24*time.Hour))
	}
	if err != nil {
		slog.Error("load schedule", "err", err)
		b.reply(i, labelEmbed(withHint(errorEmbed("Couldn't load the schedule."), "Try again in a sec"), l), nil)
		return
	}
	embed := scheduleEmbed(followed, eps, now, b.location(ctx, scope))
	if l.isGroup() {
		embed.Title = "📅 Coming up this week for " + l.Name
	}
	edit := &discordgo.WebhookEdit{Content: &l.Note, Embeds: &[]*discordgo.MessageEmbed{embed}}
	if _, err := b.s.InteractionResponseEdit(i.Interaction, edit); err != nil {
		slog.Error("render schedule", "err", err)
	}
}

// scheduleEmbed lists the coming week's episodes, then followed titles with
// nothing in that window.
func scheduleEmbed(followed []pick.Result, eps []storage.Scheduled, now time.Time, loc *time.Location) *discordgo.MessageEmbed {
	e := &discordgo.MessageEmbed{
		Title: "📅 Coming up this week",
		Color: 0x5865f2,
	}
	if len(followed) == 0 {
		e.Description = "Nothing's followed here yet. Hit 🔔 **Follow** on a show or anime pick, or use `/follow`."
		return e
	}

	var lines []string
	hasEpisode := map[string]bool{}
	length := 0
	for _, s := range eps {
		if !upcoming(s.Episode, now) {
			continue
		}
		hasEpisode[s.Item.ID] = true
		line := "**" + escape(truncate(s.Item.Title, 80)) + "** · " + episodeWhen(s.Episode, loc)
		if length+len(line)+1 > maxDescription {
			break
		}
		lines = append(lines, line)
		length += len(line) + 1
	}
	if len(lines) == 0 {
		lines = append(lines, "No new episodes in the next week.")
	}

	var quiet []string
	for _, r := range followed {
		if !hasEpisode[r.ID] {
			quiet = append(quiet, escape(r.Title))
		}
	}
	if len(quiet) > 0 {
		e.Fields = []*discordgo.MessageEmbedField{{
			Name:  "Also following (nothing this week)",
			Value: truncate(strings.Join(quiet, ", "), 1024),
		}}
	}
	e.Description = strings.Join(lines, "\n")
	e.Footer = &discordgo.MessageEmbedFooter{Text: fmt.Sprintf("%d followed here · times are in your time zone", len(followed))}
	return e
}

// handleNotifications shows or changes where and when notifications go.
func (b *Bot) handleNotifications(i *discordgo.InteractionCreate, opts []*discordgo.ApplicationCommandInteractionDataOption) {
	if !b.ackEphemeral(i) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
	defer cancel()

	scope := scopeOf(i)
	// Check the time zone before saving anything, so a typo doesn't leave
	// the channel half-changed.
	for _, o := range opts {
		if o.Name == "channel" && i.GuildID != "" {
			ch := o.ChannelValue(nil)
			if perms, ok := b.botPermsIn(ch.ID); ok {
				if missing := missingPerms(perms); missing != nil {
					b.reply(i, withHint(errorEmbed(cantPostMessage(ch.ID, missing)+" Nothing was changed."), "Check the channel's permissions for my role"), nil)
					return
				}
			}
		}
		if o.Name != "timezone" {
			continue
		}
		tz := strings.TrimSpace(o.StringValue())
		if strings.EqualFold(tz, "UTC") {
			continue
		}
		if _, err := time.LoadLocation(tz); err != nil || tz == "" || tz == "Local" {
			b.reply(i, withHint(errorEmbed(fmt.Sprintf("I don't know the time zone %q, so nothing was changed.", tz)), "Pick one from the list, like America/New_York"), nil)
			return
		}
	}

	var notes []string
	for _, o := range opts {
		switch o.Name {
		case "channel":
			if i.GuildID == "" {
				notes = append(notes, "Channels only apply in a server; here I DM you.")
				continue
			}
			ch := o.ChannelValue(nil)
			if err := b.store.SetChannel(ctx, scope, ch.ID); err != nil {
				slog.Error("set channel", "err", err)
				b.reply(i, withHint(errorEmbed("Couldn't save that."), "Try again in a sec"), nil)
				return
			}
		case "timezone":
			tz := strings.TrimSpace(o.StringValue())
			if strings.EqualFold(tz, "UTC") {
				tz = ""
			}
			if err := b.store.SetTimezone(ctx, scope, tz); err != nil {
				slog.Error("set timezone", "err", err)
				b.reply(i, withHint(errorEmbed("Couldn't save that."), "Try again in a sec"), nil)
				return
			}
		}
	}

	st, err := b.store.Settings(ctx, scope)
	if err != nil {
		slog.Error("load settings", "err", err)
		b.reply(i, withHint(errorEmbed("Couldn't load the settings."), "Try again in a sec"), nil)
		return
	}
	b.recheckChannel(ctx, scope, &st)
	b.reply(i, settingsEmbed(st, i.GuildID != "", notes), nil)
}

// settingsEmbed shows where new-episode pings go and the time zone.
func settingsEmbed(st storage.Settings, inGuild bool, notes []string) *discordgo.MessageEmbed {
	where := "By DM"
	problem := ""
	if inGuild {
		where = "Not set yet: the first 🔔 Follow picks the channel it's used in"
		if st.ChannelID != "" {
			where = "<#" + st.ChannelID + ">"
		}
		if problem = channelProblem(st); problem != "" {
			notes = append([]string{problem}, notes...)
			where += " (not working)"
		}
	}
	tz := st.Timezone
	if tz == "" {
		tz = "UTC"
	}
	e := infoEmbed("🔔 New-episode notifications", strings.Join(notes, "\n"))
	if problem != "" {
		e.Color = colorWarn
	}
	e.Fields = []*discordgo.MessageEmbedField{
		field("Channel", where, true),
		field("Time zone", tz, true),
	}
	return addFooter(e, "Shows that only have an air date are announced at noon in this time zone", "Each person can switch to DMs with /notify-me")
}

// commonZones are offered by /notifications timezone autocomplete. Any
// valid IANA name works if typed in full.
var commonZones = []string{
	"UTC",
	"America/New_York", "America/Chicago", "America/Denver", "America/Phoenix",
	"America/Los_Angeles", "America/Anchorage", "Pacific/Honolulu",
	"America/Toronto", "America/Vancouver", "America/Halifax", "America/St_Johns",
	"America/Mexico_City", "America/Bogota", "America/Lima", "America/Santiago",
	"America/Sao_Paulo", "America/Argentina/Buenos_Aires",
	"Europe/London", "Europe/Dublin", "Europe/Lisbon", "Europe/Paris", "Europe/Berlin",
	"Europe/Madrid", "Europe/Rome", "Europe/Amsterdam", "Europe/Stockholm", "Europe/Warsaw",
	"Europe/Athens", "Europe/Helsinki", "Europe/Istanbul", "Europe/Moscow",
	"Africa/Lagos", "Africa/Cairo", "Africa/Johannesburg", "Africa/Nairobi",
	"Asia/Dubai", "Asia/Karachi", "Asia/Kolkata", "Asia/Dhaka", "Asia/Bangkok",
	"Asia/Jakarta", "Asia/Singapore", "Asia/Manila", "Asia/Shanghai", "Asia/Hong_Kong",
	"Asia/Taipei", "Asia/Seoul", "Asia/Tokyo",
	"Australia/Perth", "Australia/Adelaide", "Australia/Brisbane", "Australia/Sydney",
	"Australia/Melbourne", "Pacific/Auckland",
}

// zoneChoices filters commonZones by what's been typed. A full valid name
// that isn't in the list is offered first.
func zoneChoices(typed string) []*discordgo.ApplicationCommandOptionChoice {
	typed = strings.TrimSpace(typed)
	q := strings.ToLower(strings.ReplaceAll(typed, " ", "_"))
	var out []*discordgo.ApplicationCommandOptionChoice
	if typed != "" && typed != "Local" && !slices.Contains(commonZones, typed) {
		if _, err := time.LoadLocation(typed); err == nil {
			out = append(out, &discordgo.ApplicationCommandOptionChoice{Name: typed, Value: typed})
		}
	}
	for _, z := range commonZones {
		if len(out) == autocompleteLimit {
			break
		}
		if strings.Contains(strings.ToLower(z), q) {
			out = append(out, &discordgo.ApplicationCommandOptionChoice{Name: strings.ReplaceAll(z, "_", " "), Value: z})
		}
	}
	return out
}

// matching keeps the titles whose name contains what's been typed.
func matching(rs []pick.Result, typed string) []pick.Result {
	q := normalizeQuery(typed)
	var out []pick.Result
	for _, r := range rs {
		if strings.Contains(normalizeQuery(r.Title), q) {
			out = append(out, r)
		}
	}
	return out
}

// titleChoices turns titles into autocomplete choices whose values are
// title IDs, dropping repeats and stopping at Discord's limit.
func titleChoices(rs []pick.Result) []*discordgo.ApplicationCommandOptionChoice {
	out := []*discordgo.ApplicationCommandOptionChoice{}
	seen := map[string]bool{}
	for _, r := range rs {
		if len(out) == autocompleteLimit {
			break
		}
		if seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		out = append(out, &discordgo.ApplicationCommandOptionChoice{Name: choiceLabel(r), Value: r.ID})
	}
	return out
}

// onAutocomplete answers autocomplete for /follow, /unfollow, /search and
// /notifications. Discord gives 3 seconds; catalog searches are cut off
// before that, and the watchlist is always offered.
func (b *Bot) onAutocomplete(i *discordgo.InteractionCreate) {
	ctx, cancel := context.WithTimeout(context.Background(), 2900*time.Millisecond)
	defer cancel()

	data := i.ApplicationCommandData()
	focused := findFocused(data.Options)
	if focused == nil {
		return
	}
	typed := focused.StringValue()

	// The list the command is for, so suggestions come from that list.
	l := func() list {
		l, deny := b.resolveList(ctx, i, stringOption(data.Options, "list"))
		if deny != "" {
			return defaultList(i)
		}
		return l
	}

	var choices []*discordgo.ApplicationCommandOptionChoice
	switch {
	case focused.Name == "list":
		choices = b.listChoices(ctx, i, typed)
	case focused.Name == "timezone":
		choices = zoneChoices(typed)
	case data.Name == "group":
		choices = b.groupChoices(ctx, userOf(i).ID, typed)
		if len(data.Options) > 0 && data.Options[0].Name == "use" {
			choices = b.listChoices(ctx, i, typed)
		}
	case data.Name == "follow":
		rs := matching(b.followCandidates(ctx, l().Scope), typed)
		rs = append(rs, b.searchTitles(ctx, typed, b.airingKinds(), autocompleteTimeout)...)
		choices = titleChoices(rs)
	case data.Name == "unfollow":
		mine, err := b.store.Followed(ctx, l().Scope, userOf(i).ID)
		if err != nil {
			slog.Warn("autocomplete follows", "err", err)
		}
		choices = titleChoices(matching(mine, typed))
	case data.Name == "search":
		choices = titleChoices(b.searchTitles(ctx, typed, b.kinds, autocompleteTimeout))
	}
	if choices == nil {
		choices = []*discordgo.ApplicationCommandOptionChoice{}
	}
	err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionApplicationCommandAutocompleteResult,
		Data: &discordgo.InteractionResponseData{Choices: choices},
	})
	if err != nil {
		slog.Warn("autocomplete", "err", err)
	}
}

// airingKinds are the configured kinds that can be followed.
func (b *Bot) airingKinds() []pick.Kind {
	var out []pick.Kind
	for _, k := range b.kinds {
		if _, ok := b.sources[k].(pick.AiringSource); ok {
			out = append(out, k)
		}
	}
	return out
}

// findFocused returns the option being typed in, looking inside
// subcommands too.
func findFocused(opts []*discordgo.ApplicationCommandInteractionDataOption) *discordgo.ApplicationCommandInteractionDataOption {
	for _, o := range opts {
		if o.Focused {
			return o
		}
		if f := findFocused(o.Options); f != nil {
			return f
		}
	}
	return nil
}

// followCandidates are the shows and anime on a scope's watchlist, ongoing
// ones first.
func (b *Bot) followCandidates(ctx context.Context, scope string) []pick.Result {
	var out []pick.Result
	for _, k := range b.airingKinds() {
		entries, _, err := b.store.Watchlist(ctx, scope, k, 200)
		if err != nil {
			slog.Warn("autocomplete watchlist", "err", err)
			continue
		}
		for _, e := range entries {
			out = append(out, e.Item)
		}
	}
	slices.SortStableFunc(out, func(a, b pick.Result) int {
		switch {
		case a.Ongoing && !b.Ongoing:
			return -1
		case !a.Ongoing && b.Ongoing:
			return 1
		}
		return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
	})
	return out
}
