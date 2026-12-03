// Package bot wires telliebot's slash commands to the title sources.
package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/mood"
	"github.com/elliepup/telliebot/internal/pick"
	"github.com/elliepup/telliebot/internal/storage"
)

const (
	kindAny       = "any"
	fromWatchlist = "watchlist"
	pickTimeout   = 15 * time.Second
)

var (
	errUnavailable    = errors.New("source not configured")
	errWatchlistEmpty = errors.New("watchlist empty")
)

var defaultColors = map[pick.Kind]int{
	pick.Anime: 0x02a9ff, // AniList blue
	pick.Movie: 0xf5c518,
	pick.Show:  0x9b59b6,
}

// request is everything the user asked for in one /pick. It round-trips
// through the reroll button's custom ID, so values must not contain ':'.
type request struct {
	Mood, Kind, Rating, Length, Era, From string
	// List is the token of the list it's for ("" for the default list).
	List string
}

func (r request) customID() string {
	parts := []string{rerollPrefix, r.Mood, r.Kind, r.Rating, r.Length, r.Era, r.From}
	if r.List != "" {
		parts = append(parts, r.List)
	}
	return strings.Join(parts, ":")
}

// parseCustomID reads a reroll button ID. Older 3- and 6-part forms are
// still accepted so buttons on existing messages keep working.
func parseCustomID(id string) (request, bool) {
	p := strings.Split(id, ":")
	if p[0] != rerollPrefix {
		return request{}, false
	}
	switch len(p) {
	case 3:
		return request{Mood: p[1], Kind: p[2]}, true
	case 6:
		return request{Mood: p[1], Kind: p[2], Rating: p[3], Length: p[4], Era: p[5]}, true
	case 7:
		return request{Mood: p[1], Kind: p[2], Rating: p[3], Length: p[4], Era: p[5], From: p[6]}, true
	case 8:
		return request{Mood: p[1], Kind: p[2], Rating: p[3], Length: p[4], Era: p[5], From: p[6], List: p[7]}, true
	}
	return request{}, false
}

// Bot is a running Discord session.
type Bot struct {
	s       *discordgo.Session
	guildID string
	sources map[pick.Kind]pick.Source
	kinds   []pick.Kind // configured kinds, sorted, for stable choices
	store   *storage.Store

	votesMu sync.Mutex
	votes   map[string]*vote // open votes by ID

	search *searcher
	msg    messenger // b.s, swapped out in tests
	// permsIn returns the bot's permissions in a channel. nil uses the
	// gateway cache; tests set it.
	permsIn      func(channelID string) (int64, bool)
	now          func() time.Time // time.Now, swapped out in tests
	stopNotifier context.CancelFunc
	notifierDone chan struct{}
	// commandIDs maps command names to their IDs once registered, for
	// clickable mentions in /help.
	commandIDs atomic.Pointer[map[string]string]
}

// New creates a bot. Call Open to connect.
func New(token, guildID string, sources map[pick.Kind]pick.Source, store *storage.Store) (*Bot, error) {
	if len(sources) == 0 {
		return nil, errors.New("no title sources configured")
	}
	if store == nil {
		return nil, errors.New("no store configured")
	}
	s, err := discordgo.New("Bot " + token)
	if err != nil {
		return nil, fmt.Errorf("create session: %w", err)
	}
	s.Identify.Intents = discordgo.IntentsGuilds

	b := &Bot{s: s, guildID: guildID, sources: sources, store: store, votes: map[string]*vote{}, search: newSearcher(), msg: s, now: time.Now}
	for k := range sources {
		b.kinds = append(b.kinds, k)
	}
	sort.Slice(b.kinds, func(i, j int) bool { return b.kinds[i] < b.kinds[j] })

	s.AddHandler(b.onInteraction)
	return b, nil
}

// Open connects to Discord and registers slash commands.
func (b *Bot) Open() error {
	if err := b.s.Open(); err != nil {
		return fmt.Errorf("open gateway: %w", err)
	}
	cmds, err := b.s.ApplicationCommandBulkOverwrite(b.s.State.User.ID, b.guildID, b.commands())
	if err != nil {
		b.s.Close()
		return fmt.Errorf("register commands: %w", err)
	}
	b.setCommandIDs(cmds)
	slog.Info("connected", "user", b.s.State.User.Username, "commands", len(cmds), "guild", b.guildID)

	ctx, cancel := context.WithCancel(context.Background())
	b.stopNotifier, b.notifierDone = cancel, make(chan struct{})
	go func() {
		defer close(b.notifierDone)
		b.runNotifier(ctx)
	}()
	return nil
}

// Close stops the notifier and disconnects from Discord.
func (b *Bot) Close() error {
	if b.stopNotifier != nil {
		b.stopNotifier()
		<-b.notifierDone
	}
	return b.s.Close()
}

func toOptionChoices(cs []pick.Choice) []*discordgo.ApplicationCommandOptionChoice {
	out := make([]*discordgo.ApplicationCommandOptionChoice, 0, len(cs))
	for _, c := range cs {
		out = append(out, &discordgo.ApplicationCommandOptionChoice{Name: c.Label, Value: c.Key})
	}
	return out
}

func (b *Bot) commands() []*discordgo.ApplicationCommand {
	moodChoices := make([]*discordgo.ApplicationCommandOptionChoice, 0, len(mood.All))
	for _, m := range mood.All {
		moodChoices = append(moodChoices, &discordgo.ApplicationCommandOptionChoice{
			Name: m.Emoji + " " + m.Label, Value: m.Key,
		})
	}

	typeChoices := []*discordgo.ApplicationCommandOptionChoice{{Name: "Anything", Value: kindAny}}
	for _, k := range b.kinds {
		typeChoices = append(typeChoices, &discordgo.ApplicationCommandOptionChoice{
			Name: k.Label(), Value: string(k),
		})
	}

	// The watchlist can hold any kind, even ones not configured right now.
	allKinds := []*discordgo.ApplicationCommandOptionChoice{
		{Name: pick.Anime.Label(), Value: string(pick.Anime)},
		{Name: pick.Movie.Label(), Value: string(pick.Movie)},
		{Name: pick.Show.Label(), Value: string(pick.Show)},
	}

	str := discordgo.ApplicationCommandOptionString
	pickOpts := []*discordgo.ApplicationCommandOption{
		{Type: str, Name: "mood", Description: "How are you feeling?", Choices: moodChoices},
		{Type: str, Name: "type", Description: "What kind of thing to watch", Choices: typeChoices},
		{Type: str, Name: "min_rating", Description: fmt.Sprintf("Minimum rating out of 10 (default %.1f)", pick.DefaultMinRating), Choices: toOptionChoices(pick.RatingChoices)},
		{Type: str, Name: "length", Description: "How much time you've got", Choices: toOptionChoices(pick.LengthChoices)},
		{Type: str, Name: "era", Description: "When it came out", Choices: toOptionChoices(pick.EraChoices)},
		{Type: str, Name: "from", Description: "Where to pick from", Choices: []*discordgo.ApplicationCommandOptionChoice{
			{Name: "🌐 Everything (default)", Value: "everything"},
			{Name: "⭐ Our watchlist (ignores mood and filters)", Value: fromWatchlist},
		}},
		listOption(),
	}
	return []*discordgo.ApplicationCommand{
		{
			Name:        "pick",
			Description: "Pick something random to watch",
			Options:     pickOpts,
		},
		{
			Name:        "vote",
			Description: "Vote between a few random picks",
			Options:     b.voteOptions(pickOpts),
		},
		{
			Name:        "watchlist",
			Description: "Show your saved watchlist",
			Options: []*discordgo.ApplicationCommandOption{
				{Type: str, Name: "type", Description: "Only show one type", Choices: allKinds},
				listOption(),
			},
		},
		{
			Name:        "follow",
			Description: "Get pinged when new episodes of a show or anime air",
			Options: []*discordgo.ApplicationCommandOption{
				{Type: str, Name: "title", Description: "A show or anime: type to search, or pick from your watchlist", Required: true, Autocomplete: true},
				listOption(),
			},
		},
		{
			Name:        "unfollow",
			Description: "Stop new-episode pings for a title",
			Options: []*discordgo.ApplicationCommandOption{
				{Type: str, Name: "title", Description: "One of the titles you follow", Required: true, Autocomplete: true},
				listOption(),
			},
		},
		{
			Name:        "following",
			Description: "See the shows and anime you get new-episode pings for",
			Options:     []*discordgo.ApplicationCommandOption{listOption()},
		},
		{
			Name:        "search",
			Description: "Look up a show, movie, or anime by name",
			Options: []*discordgo.ApplicationCommandOption{
				{Type: str, Name: "title", Description: "What to look for", Required: true, Autocomplete: true},
				listOption(),
			},
		},
		{
			Name:        "schedule",
			Description: "New episodes coming up this week for what's followed here",
			Options:     []*discordgo.ApplicationCommandOption{listOption()},
		},
		{
			Name:                     "notifications",
			Description:              "Show or set where new-episode pings go and the time zone",
			DefaultMemberPermissions: &manageServer,
			Options: []*discordgo.ApplicationCommandOption{
				{
					Type:         discordgo.ApplicationCommandOptionChannel,
					Name:         "channel",
					Description:  "Where to post new-episode pings in this server",
					ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText, discordgo.ChannelTypeGuildNews},
				},
				{Type: str, Name: "timezone", Description: "Your time zone, like America/New_York", Autocomplete: true},
			},
		},
		notifyMeCommandDef(),
		groupCommandDef(),
		helpCommandDef,
	}
}

// manageServer limits /notifications to server managers by default. Server
// admins can change who sees it under Integrations; in DMs it always works.
var manageServer int64 = discordgo.PermissionManageGuild

func (b *Bot) onInteraction(_ *discordgo.Session, i *discordgo.InteractionCreate) {
	switch i.Type {
	case discordgo.InteractionApplicationCommand:
		data := i.ApplicationCommandData()
		var l list
		if usesList[data.Name] {
			ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
			var deny string
			l, deny = b.resolveList(ctx, i, stringOption(data.Options, "list"))
			cancel()
			if deny != "" {
				b.denyEphemeral(i, deny)
				return
			}
		}
		switch data.Name {
		case "pick":
			req := parseRequest(data.Options)
			req.List = l.Token
			b.respond(i, discordgo.InteractionResponseDeferredChannelMessageWithSource, req, l, l.Note)
		case "vote":
			count, timer := defaultVoteOptions, ""
			for _, o := range data.Options {
				switch o.Name {
				case "count":
					count = min(max(int(o.IntValue()), minVoteOptions), maxVoteOptions)
				case "timer":
					timer = o.StringValue()
				}
			}
			req := parseRequest(data.Options)
			req.List = l.Token
			b.handleVoteCommand(i, req, l, count, timer)
		case "watchlist":
			kind := ""
			for _, o := range data.Options {
				if o.Name == "type" {
					kind = o.StringValue()
				}
			}
			b.handleWatchlist(i, l, kind)
		case "follow":
			b.handleFollow(i, l, stringOption(data.Options, "title"))
		case "unfollow":
			b.handleUnfollowCommand(i, l, stringOption(data.Options, "title"))
		case "following":
			b.handleFollowing(i, l)
		case "search":
			b.handleSearch(i, l, stringOption(data.Options, "title"))
		case "schedule":
			b.handleSchedule(i, l)
		case "notifications":
			b.handleNotifications(i, data.Options)
		case "notify-me":
			b.handleNotifyMe(i, l, stringOption(data.Options, "how"))
		case "group":
			b.handleGroup(i)
		case "help":
			b.handleHelp(i)
		}
		// /notify-me shows any DM trouble itself.
		if data.Name != "notify-me" {
			b.tellDMFailures(i)
		}
		b.warnChannelFailure(i)

	case discordgo.InteractionApplicationCommandAutocomplete:
		b.onAutocomplete(i)

	case discordgo.InteractionMessageComponent:
		b.onComponent(i)
	}
}

// usesList are the commands with a list option, which is resolved before
// they run.
var usesList = map[string]bool{
	"pick": true, "vote": true, "watchlist": true, "follow": true,
	"unfollow": true, "following": true, "search": true, "schedule": true,
	"notify-me": true,
}

// stringOption returns a string option's value, or "" if it wasn't given.
func stringOption(opts []*discordgo.ApplicationCommandInteractionDataOption, name string) string {
	for _, o := range opts {
		if o.Name == name {
			return o.StringValue()
		}
	}
	return ""
}

// parseRequest reads the options shared by /pick and /vote. Unknown option
// names (like /vote's count and timer) are ignored.
func parseRequest(opts []*discordgo.ApplicationCommandInteractionDataOption) request {
	req := request{Mood: mood.Surprise.Key, Kind: kindAny}
	for _, o := range opts {
		switch o.Name {
		case "mood":
			req.Mood = o.StringValue()
		case "type":
			req.Kind = o.StringValue()
		case "min_rating":
			req.Rating = o.StringValue()
		case "length":
			req.Length = o.StringValue()
		case "era":
			req.Era = o.StringValue()
		case "from":
			if o.StringValue() == fromWatchlist {
				req.From = fromWatchlist
			}
		}
	}
	return req
}

// ack acknowledges an interaction right away; Discord allows only 3 seconds.
func (b *Bot) ack(i *discordgo.InteractionCreate, t discordgo.InteractionResponseType) bool {
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: t}); err != nil {
		slog.Error("ack interaction", "err", err)
		return false
	}
	return true
}

// respond acknowledges the interaction, then fetches a pick and edits the
// response with it.
func (b *Bot) respond(i *discordgo.InteractionCreate, ack discordgo.InteractionResponseType, req request, l list, note string) {
	if !b.ack(i, ack) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
	defer cancel()
	b.pickAndRender(ctx, i, req, l, note)
}

// pickAndRender picks a title for req from list l and edits the (already
// acknowledged) interaction response with it. note, if set, is shown above
// the pick.
func (b *Bot) pickAndRender(ctx context.Context, i *discordgo.InteractionCreate, req request, l list, note string) {
	scope := l.Scope
	req.List = l.Token
	m, ok := mood.Get(req.Mood)
	if !ok {
		m = mood.Surprise
	}

	res, err := b.choose(ctx, scope, req, m)

	edit := &discordgo.WebhookEdit{}
	var components []discordgo.MessageComponent
	if err != nil {
		slog.Warn("pick failed", "request", req, "err", err)
		edit.Content = &note
		edit.Embeds = &[]*discordgo.MessageEmbed{labelEmbed(pickErrorEmbed(err, req), l)}
		components = pickComponents(req, nil, false)
	} else {
		saved := req.From == fromWatchlist
		if !saved {
			if saved, err = b.store.InWatchlist(ctx, scope, res.ID); err != nil {
				slog.Warn("check watchlist", "err", err)
			}
		}
		edit.Content = &note
		edit.Embeds = &[]*discordgo.MessageEmbed{labelEmbed(toEmbed(res, m, req), l)}
		components = pickComponents(req, &res, saved)
	}
	edit.Components = &components

	if _, err := b.s.InteractionResponseEdit(i.Interaction, edit); err != nil {
		slog.Error("edit interaction response", "err", err)
	}
}

// choose returns a title for req: a random saved one when picking from the
// watchlist, otherwise a fresh pick from the sources that skips seen titles.
func (b *Bot) choose(ctx context.Context, scope string, req request, m mood.Mood) (pick.Result, error) {
	if req.From == fromWatchlist {
		kind := pick.Kind(req.Kind)
		if req.Kind == kindAny {
			kind = ""
		}
		r, ok, err := b.store.RandomFromWatchlist(ctx, scope, kind)
		if err != nil {
			return r, err
		}
		if !ok {
			return r, errWatchlistEmpty
		}
		return r, nil
	}

	f := pick.ParseFilters(req.Rating, req.Length, req.Era)
	if seen, err := b.store.SeenKeys(ctx, scope); err != nil {
		slog.Warn("load seen list; picking without it", "err", err)
	} else {
		f.Exclude = seen
	}

	res, err := b.pick(ctx, req.Kind, m, f)
	if err != nil {
		return res, err
	}
	// Cache the title so Seen it / Save can refer to it by ID.
	if err := b.store.SaveItem(ctx, res); err != nil {
		slog.Warn("cache item", "id", res.ID, "err", err)
	}
	return res, nil
}

// pickErrorEmbed explains why a pick failed, with what to try next.
func pickErrorEmbed(err error, req request) *discordgo.MessageEmbed {
	if msg, ok := rateLimitMessage(err); ok {
		return errorEmbed(msg)
	}
	switch {
	case errors.Is(err, errWatchlistEmpty):
		if req.Kind != kindAny && req.Kind != "" {
			kinds := strings.ToLower(pick.Kind(req.Kind).Label()) + "s"
			return withHint(warnEmbed("", fmt.Sprintf("No %s on your watchlist yet.", kinds)), "Hit ⭐ Save on a pick to add one")
		}
		return withHint(warnEmbed("", "Your watchlist is empty."), "Hit ⭐ Save on a pick to add something")
	case errors.Is(err, pick.ErrNoResults):
		return withHint(warnEmbed("", "Nothing matched that (or you've seen it all!)."), "Try a different mood, or loosen the filters")
	case errors.Is(err, errUnavailable):
		return withHint(errorEmbed("That type isn't set up yet."), "Try another type")
	}
	return catalogErrorEmbed()
}

// catalogErrorEmbed is for when a title source fails.
func catalogErrorEmbed() *discordgo.MessageEmbed {
	return withHint(errorEmbed("Couldn't reach the catalog right now."), "Try again in a sec")
}

// lookupErrorEmbed explains why a title couldn't be looked up.
func lookupErrorEmbed(err error) *discordgo.MessageEmbed {
	if msg, ok := rateLimitMessage(err); ok {
		return errorEmbed(msg)
	}
	if errors.Is(err, pick.ErrNoResults) {
		return withHint(errorEmbed("Couldn't find that title."), "Pick it from the list as you type")
	}
	return catalogErrorEmbed()
}

// rateLimitMessage explains a 429 from a source, with the wait it asked for.
func rateLimitMessage(err error) (string, bool) {
	var rl *pick.RateLimitError
	if !errors.As(err, &rl) {
		return "", false
	}
	wait := "a minute"
	if secs := int(rl.RetryAfter.Round(time.Second) / time.Second); secs > 0 {
		wait = fmt.Sprintf("~%ds", secs)
	}
	return fmt.Sprintf("⏳ %s is rate-limiting us right now. Try again in %s.", rl.Source, wait), true
}

func (b *Bot) pick(ctx context.Context, kind string, m mood.Mood, f pick.Filters) (pick.Result, error) {
	k := pick.Kind(kind)
	if kind == kindAny {
		k = b.kinds[rand.IntN(len(b.kinds))]
	}
	src, ok := b.sources[k]
	if !ok {
		return pick.Result{}, errUnavailable
	}
	return src.Pick(ctx, m, f)
}

func toEmbed(r pick.Result, m mood.Mood, req request) *discordgo.MessageEmbed {
	color := r.Color
	if color == 0 {
		color = defaultColors[r.Kind]
	}

	fields := make([]*discordgo.MessageEmbedField, 0, len(r.Fields))
	for _, f := range r.Fields {
		fields = append(fields, &discordgo.MessageEmbedField{Name: f.Name, Value: f.Value, Inline: true})
	}

	var footer []string
	if req.From == fromWatchlist {
		footer = []string{"⭐ From your watchlist", r.Kind.Label()}
	} else {
		footer = []string{m.Emoji + " " + m.Label, r.Kind.Label()}
		footer = append(footer, pick.Describe(req.Rating, req.Length, req.Era)...)
	}
	footer = append(footer, "via "+r.Source)

	e := &discordgo.MessageEmbed{
		Title:       r.Title,
		URL:         r.URL,
		Description: r.Description,
		Color:       color,
		Fields:      fields,
		Footer:      &discordgo.MessageEmbedFooter{Text: strings.Join(footer, " · ")},
	}
	if r.ImageURL != "" {
		e.Image = &discordgo.MessageEmbedImage{URL: r.ImageURL}
	}
	return e
}

// scopeOf returns whose lists an interaction uses: the server's shared list,
// or the user's own in DMs.
func scopeOf(i *discordgo.InteractionCreate) string {
	if i.GuildID != "" {
		return "guild:" + i.GuildID
	}
	if u := userOf(i); u != nil {
		return "user:" + u.ID
	}
	return "unknown"
}

func userOf(i *discordgo.InteractionCreate) *discordgo.User {
	if i.Member != nil && i.Member.User != nil {
		return i.Member.User
	}
	return i.User
}

func displayName(i *discordgo.InteractionCreate) string {
	if i.Member != nil && i.Member.Nick != "" {
		return i.Member.Nick
	}
	u := userOf(i)
	switch {
	case u == nil:
		return "Someone"
	case u.GlobalName != "":
		return u.GlobalName
	}
	return u.Username
}

var markdownEscaper = strings.NewReplacer(
	`\`, `\\`, `*`, `\*`, `_`, `\_`, `~`, `\~`, "`", "\\`", `|`, `\|`, `>`, `\>`, `[`, `\[`, `]`, `\]`,
)

// escape makes text safe to embed in Discord markdown.
func escape(s string) string { return markdownEscaper.Replace(s) }
