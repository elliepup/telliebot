package bot

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/elliepup/telliebot/internal/storage"
)

const (
	groupJoinPrefix    = "gjoin:"    // gjoin:<invite code>
	groupDeclinePrefix = "gdecline:" // gdecline:<invite code>
	groupDeletePrefix  = "gdelete:"  // gdelete:<group id>
	groupCancelID      = "gcancel"

	inviteTTL       = 24 * time.Hour
	codeInviteUses  = 10
	maxGroupNameLen = 50
	inviteCodeLen   = 8
	// inviteAlphabet leaves out look-alikes (0/O, 1/I/L).
	inviteAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
)

// groupReply is what a /group command or button answers with.
type groupReply struct {
	// Content holds only mentions that have to ping: mentions in embeds
	// don't notify anyone.
	Content    string
	Embed      *discordgo.MessageEmbed
	Components []discordgo.MessageComponent
	// Public replies are seen by the whole channel; the rest only by the
	// person who ran the command.
	Public bool
	// Mentions are the users the reply may ping. Nobody else is pinged.
	Mentions []string
	// Update replaces the message a button is on, instead of replying.
	Update bool
}

// fail is a private error reply.
func fail(format string, args ...any) groupReply {
	return groupReply{Embed: errorEmbed(fmt.Sprintf(format, args...))}
}

// show is a private reply with an embed.
func show(e *discordgo.MessageEmbed) groupReply { return groupReply{Embed: e} }

// about labels the reply's footer with the group it's about, unless it
// already names one (a renamed group goes by its new name).
func (r groupReply) about(name string) groupReply {
	if r.Embed != nil && (r.Embed.Footer == nil || !strings.HasPrefix(r.Embed.Footer.Text, groupLabel(""))) {
		labelFooter(r.Embed, groupLabel(name))
	}
	return r
}

// actor is the person running a command or clicking a button.
type actor struct {
	ID   string
	Name string
}

func actorOf(i *discordgo.InteractionCreate) actor {
	u := userOf(i)
	if u == nil {
		return actor{Name: "Someone"}
	}
	return actor{ID: u.ID, Name: displayName(i)}
}

// Permissions.

func canInvite(r storage.Role, policy string) bool {
	return r == storage.Owner || r == storage.Admin || policy == storage.InvitesAnyone
}

func canManage(r storage.Role) bool { return r == storage.Owner || r == storage.Admin }

// canKick: the owner can remove anyone else; admins can remove members.
func canKick(by, target storage.Role) bool { return storage.CanKick(by, target) }

// roleChanged explains a write that storage refused because the person's
// role changed after the handler checked it, like two transfers at once.
func roleChanged(m storage.Membership) groupReply {
	return show(withHint(errorEmbed(fmt.Sprintf("Your role in **%s** just changed, so nothing was changed.", escape(m.Name))),
		"Check it with /group members"))
}

func roleLabel(r storage.Role) string {
	switch r {
	case storage.Owner:
		return "owner"
	case storage.Admin:
		return "admin"
	}
	return "member"
}

func policyLabel(p string) string {
	if p == storage.InvitesAnyone {
		return "any member can invite"
	}
	return "only admins can invite"
}

// cleanGroupName trims and collapses whitespace. ok is false if the name is
// empty or too long.
func cleanGroupName(s string) (string, bool) {
	name := strings.Join(strings.Fields(s), " ")
	n := len([]rune(name))
	return name, n > 0 && n <= maxGroupNameLen
}

func newInviteCode() string {
	b := make([]byte, inviteCodeLen)
	rand.Read(b) // never fails
	for k := range b {
		b[k] = inviteAlphabet[int(b[k])%len(inviteAlphabet)]
	}
	return string(b)
}

func normalizeCode(s string) string {
	return strings.ToUpper(strings.Join(strings.Fields(s), ""))
}

// groupArgs are a /group subcommand's options.
type groupArgs struct {
	sub   string
	opts  map[string]*discordgo.ApplicationCommandInteractionDataOption
	users map[string]*discordgo.User // resolved user options
	// guildID is the server the command was used in, "" in DMs.
	guildID string
}

func (a groupArgs) str(name string) string {
	if o, ok := a.opts[name]; ok {
		return o.StringValue()
	}
	return ""
}

// user returns a user option's ID and resolved user (nil if not resolved).
func (a groupArgs) user(name string) (string, *discordgo.User) {
	o, ok := a.opts[name]
	if !ok {
		return "", nil
	}
	id, _ := o.Value.(string)
	return id, a.users[id]
}

func parseGroupArgs(i *discordgo.InteractionCreate) (groupArgs, bool) {
	data := i.ApplicationCommandData()
	if len(data.Options) == 0 {
		return groupArgs{}, false
	}
	sub := data.Options[0]
	a := groupArgs{sub: sub.Name, opts: map[string]*discordgo.ApplicationCommandInteractionDataOption{}, guildID: i.GuildID}
	for _, o := range sub.Options {
		a.opts[o.Name] = o
	}
	if data.Resolved != nil {
		a.users = data.Resolved.Users
	}
	return a, true
}

// handleGroup runs a /group subcommand.
func (b *Bot) handleGroup(i *discordgo.InteractionCreate) {
	args, ok := parseGroupArgs(i)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
	defer cancel()
	b.respondGroup(i, b.groupCommand(ctx, actorOf(i), args))
}

// handleGroupButton handles invite and delete-confirmation buttons.
func (b *Bot) handleGroupButton(i *discordgo.InteractionCreate, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), pickTimeout)
	defer cancel()
	var card *discordgo.MessageEmbed
	if i.Message != nil && len(i.Message.Embeds) > 0 {
		card = i.Message.Embeds[0]
	}
	b.respondGroup(i, b.groupButton(ctx, actorOf(i), id, card))
}

func (b *Bot) respondGroup(i *discordgo.InteractionCreate, r groupReply) {
	data := &discordgo.InteractionResponseData{
		Content:         r.Content,
		Embeds:          embeds(r.Embed),
		Components:      r.Components,
		AllowedMentions: &discordgo.MessageAllowedMentions{Users: r.Mentions},
	}
	if data.Components == nil {
		data.Components = []discordgo.MessageComponent{}
	}
	typ := discordgo.InteractionResponseChannelMessageWithSource
	if r.Update {
		typ = discordgo.InteractionResponseUpdateMessage
	} else if !r.Public {
		data.Flags = discordgo.MessageFlagsEphemeral
	}
	if err := b.s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{Type: typ, Data: data}); err != nil {
		slog.Error("respond to group interaction", "err", err)
	}
}

const groupErrorMessage = "Something went wrong. Try again?"

func (b *Bot) groupCommand(ctx context.Context, a actor, args groupArgs) groupReply {
	switch args.sub {
	case "create":
		return b.groupCreate(ctx, a, args)
	case "join":
		return b.groupJoinByCode(ctx, a, args.str("code"))
	case "list":
		return b.groupList(ctx, a)
	case "use":
		return b.groupUse(ctx, a, args.str("group"))
	}

	m, deny := b.chooseGroup(ctx, a, args.str("group"))
	if deny != "" {
		return fail("%s", deny)
	}
	var r groupReply
	switch args.sub {
	case "invite":
		r = b.groupInvite(ctx, a, m, args)
	case "leave":
		r = b.groupLeave(ctx, a, m)
	case "members":
		r = b.groupMembers(ctx, m)
	case "kick":
		r = b.groupKick(ctx, a, m, args)
	case "role":
		r = b.groupRole(ctx, a, m, args)
	case "settings":
		r = b.groupSettings(ctx, a, m, args)
	case "rename":
		r = b.groupRename(ctx, a, m, args)
	case "transfer":
		r = b.groupTransfer(ctx, a, m, args)
	case "delete":
		r = b.groupDeletePrompt(ctx, m)
	default:
		return fail("Unknown command.")
	}
	return r.about(m.Name)
}

// chooseGroup finds the group a command is about. value is a group ID from
// autocomplete, or a typed name. With no value, a user in exactly one group
// gets that one. deny explains why there's no group otherwise.
func (b *Bot) chooseGroup(ctx context.Context, a actor, value string) (m storage.Membership, deny string) {
	gs, err := b.store.GroupsOf(ctx, a.ID)
	if err != nil {
		slog.Error("list groups", "err", err)
		return m, groupErrorMessage
	}
	if len(gs) == 0 {
		return m, "You're not in any groups yet. Make one with `/group create`."
	}
	value = strings.TrimSpace(value)
	if value == "" {
		if len(gs) == 1 {
			return gs[0], ""
		}
		return m, "You're in a few groups. Pick one with the `group` option."
	}
	if id, err := strconv.ParseInt(value, 10, 64); err == nil {
		for _, g := range gs {
			if g.ID == id {
				return g, ""
			}
		}
	}
	var match []storage.Membership
	for _, g := range gs {
		if strings.EqualFold(g.Name, value) {
			match = append(match, g)
		}
	}
	if len(match) == 1 {
		return match[0], ""
	}
	return m, fmt.Sprintf("You're not in a group called **%s**. Pick one from the list.", escape(value))
}

func (b *Bot) groupCreate(ctx context.Context, a actor, args groupArgs) groupReply {
	name, ok := cleanGroupName(args.str("name"))
	if !ok {
		return fail("Group names need 1 to %d characters.", maxGroupNameLen)
	}
	g, err := b.store.CreateGroup(ctx, name, a.ID)
	if errors.Is(err, storage.ErrTooManyGroups) {
		return fail("You're in %d groups already, which is the most you can be in. Leave one first.", storage.MaxGroupsPerUser)
	}
	if err != nil {
		slog.Error("create group", "err", err)
		return fail(groupErrorMessage)
	}
	return show(successEmbed("🎉 Made "+g.Name, "Invite people with `/group invite`.")).about(g.Name)
}

// inviteCard is the card on a personal invite, above its Join and Decline
// buttons. Its fields are updated when the invite is answered.
func inviteCard(groupName, inviterID, inviteeID string, members int, expires time.Time) *discordgo.MessageEmbed {
	e := infoEmbed("🎬 Join "+groupName+"?", fmt.Sprintf("<@%s> invited <@%s> to join **%s**.\n⭐ Shared watchlist · 🔔 New-episode pings",
		inviterID, inviteeID, escape(groupName)))
	e.Fields = []*discordgo.MessageEmbedField{
		field("Members", fmt.Sprintf("%d of %d", members, storage.MaxMembers), true),
		field("Expires", fmt.Sprintf("<t:%d:R>", expires.Unix()), true),
	}
	return labelFooter(e, groupLabel(groupName))
}

func (b *Bot) groupInvite(ctx context.Context, a actor, m storage.Membership, args groupArgs) groupReply {
	if !canInvite(m.Role, m.Invites) {
		return fail("Only admins can invite people to **%s**.", escape(m.Name))
	}
	if m.Members >= storage.MaxMembers {
		return fail("**%s** is full (%d members).", escape(m.Name), storage.MaxMembers)
	}
	inviteeID, invitee := args.user("user")
	if inviteeID != "" {
		if invitee != nil && invitee.Bot {
			return fail("Bots can't join groups.")
		}
		if inviteeID == a.ID {
			return fail("You're already in **%s**.", escape(m.Name))
		}
		if _, err := b.store.RoleIn(ctx, m.ID, inviteeID); err == nil {
			return fail("<@%s> is already in **%s**.", inviteeID, escape(m.Name))
		}
	}

	inv := storage.Invite{
		Code:      newInviteCode(),
		GroupID:   m.ID,
		InviterID: a.ID,
		InviteeID: inviteeID,
		UsesLeft:  codeInviteUses,
		ExpiresAt: b.now().Add(inviteTTL),
	}
	if inviteeID != "" {
		inv.UsesLeft = 1
	}
	err := b.store.CreateInvite(ctx, inv, b.now())
	if errors.Is(err, storage.ErrTooManyInvites) {
		return fail("**%s** has %d open invites already. Wait for some to be used or expire.", escape(m.Name), storage.MaxOpenInvites)
	}
	if err != nil {
		slog.Error("create invite", "err", err)
		return fail(groupErrorMessage)
	}

	if inviteeID == "" {
		e := infoEmbed("🎟️ Invite code for "+m.Name, fmt.Sprintf("`%s`\nShare it with anyone: they join with `/group join code:%s`.", inv.Code, inv.Code))
		e.Fields = []*discordgo.MessageEmbedField{
			field("Uses", strconv.Itoa(inv.UsesLeft), true),
			field("Expires", fmt.Sprintf("<t:%d:R>", inv.ExpiresAt.Unix()), true),
		}
		return show(e)
	}
	return groupReply{
		// The mention stays in the content: only there does it ping.
		Content: "<@" + inviteeID + ">",
		Embed:   inviteCard(m.Name, a.ID, inviteeID, m.Members, inv.ExpiresAt),
		Components: []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: "Join", Style: discordgo.SuccessButton, CustomID: groupJoinPrefix + inv.Code, Emoji: &discordgo.ComponentEmoji{Name: "✅"}},
			discordgo.Button{Label: "Decline", Style: discordgo.SecondaryButton, CustomID: groupDeclinePrefix + inv.Code},
		}}},
		Public:   true,
		Mentions: []string{inviteeID},
	}
}

// joinError explains why joining failed, or "" if it's not one of ours.
func joinError(err error, g storage.Group) string {
	switch {
	case errors.Is(err, storage.ErrInviteInvalid), errors.Is(err, storage.ErrNoGroup):
		return "That invite has expired or been used up. Ask for a new one."
	case errors.Is(err, storage.ErrInviteNotForYou):
		return "This invite is for someone else."
	case errors.Is(err, storage.ErrAlreadyMember):
		return fmt.Sprintf("You're already in **%s**.", escape(g.Name))
	case errors.Is(err, storage.ErrGroupFull):
		return fmt.Sprintf("**%s** is full (%d members).", escape(g.Name), storage.MaxMembers)
	case errors.Is(err, storage.ErrTooManyGroups):
		return fmt.Sprintf("You're in %d groups already, which is the most you can be in. Leave one first.", storage.MaxGroupsPerUser)
	}
	return ""
}

func (b *Bot) groupJoinByCode(ctx context.Context, a actor, code string) groupReply {
	g, err := b.store.RedeemInvite(ctx, normalizeCode(code), a.ID, b.now())
	if err != nil {
		if msg := joinError(err, g); msg != "" {
			return fail("%s", msg)
		}
		slog.Error("join group", "err", err)
		return fail(groupErrorMessage)
	}
	return show(successEmbed("🎉 You joined "+g.Name, fmt.Sprintf("You're one of %s. Switch to its list with `/group use`.", plural(g.Members, "member")))).about(g.Name)
}

func (b *Bot) groupLeave(ctx context.Context, a actor, m storage.Membership) groupReply {
	if m.Role == storage.Owner {
		if m.Members > 1 {
			return fail("You own **%s**. Hand it to someone with `/group transfer` first, or delete it with `/group delete`.", escape(m.Name))
		}
		return b.groupDeletePrompt(ctx, m)
	}
	if err := b.store.RemoveMember(ctx, m.ID, a.ID, a.ID); err != nil {
		slog.Error("leave group", "err", err)
		return fail(groupErrorMessage)
	}
	return show(successEmbed("👋 You left "+m.Name, ""))
}

func (b *Bot) groupMembers(ctx context.Context, m storage.Membership) groupReply {
	ms, err := b.store.Members(ctx, m.ID)
	if err != nil {
		slog.Error("list members", "err", err)
		return fail(groupErrorMessage)
	}
	return show(membersEmbed(m, ms))
}

// membersEmbed lists a group's members by role. Mentions in embeds show
// as names and never ping.
func membersEmbed(m storage.Membership, ms []storage.GroupMember) *discordgo.MessageEmbed {
	var owner, admins, members []string
	for _, mem := range ms {
		switch mem.Role {
		case storage.Owner:
			owner = append(owner, "👑 <@"+mem.UserID+">")
		case storage.Admin:
			admins = append(admins, "🛡️ <@"+mem.UserID+">")
		default:
			members = append(members, "<@"+mem.UserID+">")
		}
	}
	e := infoEmbed("Who's in "+m.Name, "")
	e.Fields = append(e.Fields, listFields("Owner", owner)...)
	e.Fields = append(e.Fields, listFields(fmt.Sprintf("Admins (%d)", len(admins)), admins)...)
	e.Fields = append(e.Fields, listFields(fmt.Sprintf("Members (%d)", len(members)), members)...)
	return addFooter(e, plural(len(ms), "member"), policyLabel(m.Invites))
}

func (b *Bot) groupKick(ctx context.Context, a actor, m storage.Membership, args groupArgs) groupReply {
	target, _ := args.user("user")
	if target == a.ID {
		return fail("To leave, use `/group leave`.")
	}
	r, err := b.store.RoleIn(ctx, m.ID, target)
	if errors.Is(err, storage.ErrNotMember) {
		return fail("<@%s> isn't in **%s**.", target, escape(m.Name))
	} else if err != nil {
		slog.Error("look up member", "err", err)
		return fail(groupErrorMessage)
	}
	if !canKick(m.Role, r) {
		switch {
		case r == storage.Owner:
			return fail("The owner can't be removed from **%s**.", escape(m.Name))
		case m.Role == storage.Admin:
			return fail("Only the owner can remove admins from **%s**.", escape(m.Name))
		}
		return fail("Only admins can remove members from **%s**.", escape(m.Name))
	}
	if err := b.store.RemoveMember(ctx, m.ID, a.ID, target); errors.Is(err, storage.ErrNotAllowed) {
		return roleChanged(m)
	} else if errors.Is(err, storage.ErrNotMember) {
		return fail("<@%s> isn't in **%s**.", target, escape(m.Name))
	} else if err != nil {
		slog.Error("remove member", "err", err)
		return fail(groupErrorMessage)
	}
	return show(successEmbed("Member removed", fmt.Sprintf("Removed <@%s> from **%s**.", target, escape(m.Name))))
}

func (b *Bot) groupRole(ctx context.Context, a actor, m storage.Membership, args groupArgs) groupReply {
	if m.Role != storage.Owner {
		return fail("Only the owner of **%s** can change roles.", escape(m.Name))
	}
	target, _ := args.user("user")
	if target == a.ID {
		return fail("You're the owner. To hand that over, use `/group transfer`.")
	}
	role := storage.Role(args.str("role"))
	if role != storage.Admin && role != storage.Member {
		return fail("Pick admin or member.")
	}
	if err := b.store.SetRole(ctx, m.ID, a.ID, target, role); errors.Is(err, storage.ErrNotAllowed) {
		return roleChanged(m)
	} else if errors.Is(err, storage.ErrNotMember) {
		return fail("<@%s> isn't in **%s**.", target, escape(m.Name))
	} else if err != nil {
		slog.Error("set role", "err", err)
		return fail(groupErrorMessage)
	}
	article := "a"
	if role == storage.Admin {
		article = "an"
	}
	return show(successEmbed("🛡️ Role changed", fmt.Sprintf("<@%s> is now %s %s of **%s**.", target, article, roleLabel(role), escape(m.Name))))
}

func (b *Bot) groupSettings(ctx context.Context, a actor, m storage.Membership, args groupArgs) groupReply {
	tz, hasTZ := args.opts["timezone"]
	ch, hasCh := args.opts["channel"]
	noCh := false
	if o, ok := args.opts["no_channel"]; ok {
		noCh = o.BoolValue()
	}
	if (args.str("invites") != "" || hasTZ || hasCh || noCh) && !canManage(m.Role) {
		return fail("Only admins can change **%s**'s settings.", escape(m.Name))
	}
	scope := storage.GroupScope(m.ID)

	// Check everything before saving anything, so a mistake changes nothing.
	zone := ""
	if hasTZ {
		zone = strings.TrimSpace(tz.StringValue())
		if strings.EqualFold(zone, "UTC") {
			zone = ""
		} else if _, err := time.LoadLocation(zone); err != nil || zone == "" || zone == "Local" {
			return show(withHint(errorEmbed(fmt.Sprintf("I don't know the time zone %q, so nothing was changed.", zone)),
				"Pick one from the list, like America/New_York"))
		}
	}
	channelID := ""
	if hasCh {
		if noCh {
			return fail("Pick a channel or `no_channel`, not both.")
		}
		if args.guildID == "" {
			return fail("Set the channel from the server it's in.")
		}
		channelID = ch.ChannelValue(nil).ID
		if perms, ok := b.botPermsIn(channelID); ok {
			if missing := missingPerms(perms); missing != nil {
				return show(withHint(errorEmbed(cantPostMessage(channelID, missing)+" Nothing was changed."), "Check the channel's permissions for my role"))
			}
		}
	}

	if hasTZ {
		if err := b.store.SetTimezone(ctx, scope, zone); err != nil {
			slog.Error("set timezone", "err", err)
			return fail(groupErrorMessage)
		}
	}
	if hasCh || noCh {
		if err := b.store.SetGroupChannel(ctx, scope, args.guildID, channelID); err != nil {
			slog.Error("set group channel", "err", err)
			return fail(groupErrorMessage)
		}
	}
	if policy := args.str("invites"); policy != "" {
		if err := b.store.SetInvitePolicy(ctx, m.ID, a.ID, policy); errors.Is(err, storage.ErrNotAllowed) {
			return roleChanged(m)
		} else if err != nil {
			slog.Error("set invite policy", "err", err)
			return fail(groupErrorMessage)
		}
		m.Invites = policy
	}
	st, err := b.store.Settings(ctx, scope)
	if err != nil {
		slog.Warn("load settings", "err", err)
	}
	b.recheckChannel(ctx, scope, &st)
	return show(groupSettingsEmbed(m, st))
}

// groupSettingsEmbed shows a group's settings.
func groupSettingsEmbed(m storage.Membership, st storage.Settings) *discordgo.MessageEmbed {
	zone := st.Timezone
	if zone == "" {
		zone = "UTC"
	}
	channel := "None: alerts come by DM"
	pings := "By DM to each follower"
	if st.ChannelID != "" {
		channel = "<#" + st.ChannelID + ">"
		pings = "By DM, or in the channel for members who choose it with /notify-me"
	}
	problem := channelProblem(st)
	if problem != "" {
		channel += " (not working)"
	}
	e := infoEmbed("⚙️ "+m.Name+" settings", problem)
	if problem != "" {
		e.Color = colorWarn
	}
	e.Fields = []*discordgo.MessageEmbedField{
		field("Owner", "<@"+m.OwnerID+">", true),
		field("Members", fmt.Sprintf("%d of %d", m.Members, storage.MaxMembers), true),
		field("Invites", capitalize(policyLabel(m.Invites)), true),
		field("Time zone", zone, true),
		field("Channel", channel, true),
		field("Pings", pings, true),
	}
	return addFooter(e, "Shows that only have an air date are announced at noon in this time zone")
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

func (b *Bot) groupRename(ctx context.Context, a actor, m storage.Membership, args groupArgs) groupReply {
	if m.Role != storage.Owner {
		return fail("Only the owner can rename **%s**.", escape(m.Name))
	}
	name, ok := cleanGroupName(args.str("name"))
	if !ok {
		return fail("Group names need 1 to %d characters.", maxGroupNameLen)
	}
	if err := b.store.RenameGroup(ctx, m.ID, a.ID, name); errors.Is(err, storage.ErrNotAllowed) {
		return roleChanged(m)
	} else if err != nil {
		slog.Error("rename group", "err", err)
		return fail(groupErrorMessage)
	}
	return show(successEmbed("✏️ Renamed to "+name, fmt.Sprintf("**%s** is now **%s**.", escape(m.Name), escape(name)))).about(name)
}

func (b *Bot) groupTransfer(ctx context.Context, a actor, m storage.Membership, args groupArgs) groupReply {
	if m.Role != storage.Owner {
		return fail("Only the owner can hand over **%s**.", escape(m.Name))
	}
	target, _ := args.user("user")
	if target == a.ID {
		return fail("You already own **%s**.", escape(m.Name))
	}
	if err := b.store.TransferOwnership(ctx, m.ID, a.ID, target); errors.Is(err, storage.ErrNotAllowed) {
		return roleChanged(m)
	} else if errors.Is(err, storage.ErrNotMember) {
		return fail("<@%s> isn't in **%s**. Invite them first.", target, escape(m.Name))
	} else if err != nil {
		slog.Error("transfer group", "err", err)
		return fail(groupErrorMessage)
	}
	return show(successEmbed("👑 New owner", fmt.Sprintf("<@%s> now owns **%s**. You're an admin.", target, escape(m.Name))))
}

func (b *Bot) groupDeletePrompt(ctx context.Context, m storage.Membership) groupReply {
	if m.Role != storage.Owner {
		return fail("Only the owner can delete **%s**.", escape(m.Name))
	}
	saved, follows, err := b.store.GroupStats(ctx, m.ID)
	if err != nil {
		slog.Error("group stats", "err", err)
		return fail(groupErrorMessage)
	}
	e := warnEmbed("🗑️ Delete "+m.Name+"?", "Its saved titles and follows go with it, for every member. This can't be undone.")
	e.Fields = []*discordgo.MessageEmbedField{
		field("Saved titles", strconv.Itoa(saved), true),
		field("Follows", strconv.Itoa(follows), true),
		field("Members", strconv.Itoa(m.Members), true),
	}
	return groupReply{
		Embed: e,
		Components: []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{
			discordgo.Button{Label: "Delete", Style: discordgo.DangerButton, CustomID: groupDeletePrefix + strconv.FormatInt(m.ID, 10)},
			discordgo.Button{Label: "Cancel", Style: discordgo.SecondaryButton, CustomID: groupCancelID},
		}}},
	}
}

func (b *Bot) groupList(ctx context.Context, a actor) groupReply {
	gs, err := b.store.GroupsOf(ctx, a.ID)
	if err != nil {
		slog.Error("list groups", "err", err)
		return fail(groupErrorMessage)
	}
	if len(gs) == 0 {
		return show(withHint(infoEmbed("Your groups", "You're not in any groups yet."),
			"Make one with /group create, or join one with /group join"))
	}
	active, err := b.store.ActiveList(ctx, a.ID)
	if err != nil {
		slog.Warn("load active list", "err", err)
	}
	lines := make([]string, 0, len(gs))
	for _, g := range gs {
		line := fmt.Sprintf("**%s** · %s · %s", escape(g.Name), roleLabel(g.Role), plural(g.Members, "member"))
		if active == storage.GroupScope(g.ID) {
			line = "▶️ " + line + " · active"
		} else {
			line = "• " + line
		}
		lines = append(lines, line)
	}
	return show(addFooter(infoEmbed("Your groups", strings.Join(lines, "\n")), "Switch lists with /group use"))
}

// groupUse sets the user's active list: a group, or the default.
func (b *Bot) groupUse(ctx context.Context, a actor, value string) groupReply {
	value = strings.TrimSpace(value)
	if value == "" || strings.EqualFold(value, defaultListValue) {
		if err := b.store.SetActiveList(ctx, a.ID, ""); err != nil {
			slog.Error("set active list", "err", err)
			return fail(groupErrorMessage)
		}
		return show(successEmbed("Back to the list where you are", "Your active list is back to the server's in a server, and your own in DMs."))
	}
	m, deny := b.chooseGroup(ctx, a, value)
	if deny != "" {
		return fail("%s", deny)
	}
	if err := b.store.SetActiveList(ctx, a.ID, storage.GroupScope(m.ID)); err != nil {
		slog.Error("set active list", "err", err)
		return fail(groupErrorMessage)
	}
	return show(successEmbed("👥 Now using "+m.Name, fmt.Sprintf("Your active list is now **%s**, everywhere. `/pick`, `/vote`, `/watchlist`, `/follow`, `/following`, `/schedule`, and `/search` use it unless you choose another with their `list` option.", escape(m.Name)))).about(m.Name)
}

// groupButton handles a click on an invite or delete-confirmation button.
// card is the embed on the clicked message, if any, so an invite's card can
// be updated in place.
func (b *Bot) groupButton(ctx context.Context, a actor, id string, card *discordgo.MessageEmbed) groupReply {
	expired := func() groupReply {
		return groupReply{Embed: restyle(card, colorWarn, "⌛ Invite expired", "This invite has expired. Ask for a new one.", "Expires"), Update: true}
	}
	switch {
	case strings.HasPrefix(id, groupJoinPrefix):
		code := strings.TrimPrefix(id, groupJoinPrefix)
		g, err := b.store.RedeemInvite(ctx, code, a.ID, b.now())
		switch {
		case err == nil:
			e := restyle(card, colorSuccess, "✅ "+a.Name+" joined "+g.Name, fmt.Sprintf("<@%s> joined **%s**.", a.ID, escape(g.Name)), "Expires")
			setField(e, "Members", fmt.Sprintf("%d of %d", g.Members, storage.MaxMembers))
			return groupReply{Embed: labelFooter(e, groupLabel(g.Name)), Update: true}
		case errors.Is(err, storage.ErrInviteInvalid), errors.Is(err, storage.ErrNoGroup):
			return expired()
		}
		if msg := joinError(err, g); msg != "" {
			return fail("%s", msg)
		}
		slog.Error("join group", "err", err)
		return fail(groupErrorMessage)

	case strings.HasPrefix(id, groupDeclinePrefix):
		code := strings.TrimPrefix(id, groupDeclinePrefix)
		inv, err := b.store.DeclineInvite(ctx, code, a.ID)
		switch {
		case err == nil:
			name, title := "the group", "Invite declined"
			if g, err := b.store.Group(ctx, inv.GroupID); err == nil {
				name, title = "**"+escape(g.Name)+"**", "Invite to "+g.Name+" declined"
			}
			return groupReply{Embed: restyle(card, colorWarn, title, fmt.Sprintf("<@%s> declined the invite to %s.", a.ID, name), "Expires"), Update: true}
		case errors.Is(err, storage.ErrInviteNotForYou):
			return fail("This invite is for someone else.")
		case errors.Is(err, storage.ErrInviteInvalid):
			return expired()
		}
		slog.Error("decline invite", "err", err)
		return fail(groupErrorMessage)

	case strings.HasPrefix(id, groupDeletePrefix):
		gid, err := strconv.ParseInt(strings.TrimPrefix(id, groupDeletePrefix), 10, 64)
		if err != nil {
			return fail(groupErrorMessage)
		}
		g, err := b.store.Group(ctx, gid)
		if err == nil {
			// Checks ownership again as it deletes: it may have changed
			// since the prompt.
			err = b.store.DeleteGroup(ctx, gid, a.ID)
		}
		if errors.Is(err, storage.ErrNotAllowed) {
			return groupReply{Embed: errorEmbed("Only the owner can delete this group."), Update: true}
		} else if errors.Is(err, storage.ErrNoGroup) {
			return groupReply{Embed: infoEmbed("Already deleted", "That group no longer exists."), Update: true}
		} else if err != nil {
			slog.Error("delete group", "err", err)
			return groupReply{Embed: errorEmbed(groupErrorMessage), Update: true}
		}
		return groupReply{Embed: successEmbed("🗑️ Deleted "+g.Name, fmt.Sprintf("**%s** and its lists are gone.", escape(g.Name))), Update: true}

	case id == groupCancelID:
		return groupReply{Embed: infoEmbed("Cancelled", "Nothing was deleted."), Update: true}
	}
	return fail("Unknown button.")
}

// groupChoices offers the user's groups for a group option.
func (b *Bot) groupChoices(ctx context.Context, userID, typed string) []*discordgo.ApplicationCommandOptionChoice {
	gs, err := b.store.GroupsOf(ctx, userID)
	if err != nil {
		slog.Warn("autocomplete groups", "err", err)
	}
	q := normalizeQuery(typed)
	out := []*discordgo.ApplicationCommandOptionChoice{}
	for _, g := range gs {
		if len(out) == autocompleteLimit {
			break
		}
		if !strings.Contains(normalizeQuery(g.Name), q) {
			continue
		}
		label := fmt.Sprintf(" · %s · %s", roleLabel(g.Role), plural(g.Members, "member"))
		out = append(out, &discordgo.ApplicationCommandOptionChoice{
			Name:  truncate(g.Name, 100-len([]rune(label))) + label,
			Value: strconv.FormatInt(g.ID, 10),
		})
	}
	return out
}

// groupCommandDef is the /group command definition.
func groupCommandDef() *discordgo.ApplicationCommand {
	str := discordgo.ApplicationCommandOptionString
	user := discordgo.ApplicationCommandOptionUser
	sub := discordgo.ApplicationCommandOptionSubCommand
	groupOpt := func() *discordgo.ApplicationCommandOption {
		return &discordgo.ApplicationCommandOption{Type: str, Name: "group", Description: "Which group (not needed if you're only in one)", Autocomplete: true}
	}
	nameOpt := &discordgo.ApplicationCommandOption{Type: str, Name: "name", Description: "The group's name", Required: true, MaxLength: maxGroupNameLen}
	return &discordgo.ApplicationCommand{
		Name:        "group",
		Description: "Groups: shared lists for people who watch together",
		Options: []*discordgo.ApplicationCommandOption{
			{Type: sub, Name: "create", Description: "Make a group", Options: []*discordgo.ApplicationCommandOption{nameOpt}},
			{Type: sub, Name: "invite", Description: "Invite someone, or get a code to share if you leave out the user", Options: []*discordgo.ApplicationCommandOption{
				{Type: user, Name: "user", Description: "Who to invite"}, groupOpt(),
			}},
			{Type: sub, Name: "join", Description: "Join a group with an invite code", Options: []*discordgo.ApplicationCommandOption{
				{Type: str, Name: "code", Description: "The invite code", Required: true},
			}},
			{Type: sub, Name: "leave", Description: "Leave a group", Options: []*discordgo.ApplicationCommandOption{groupOpt()}},
			{Type: sub, Name: "members", Description: "See who's in a group", Options: []*discordgo.ApplicationCommandOption{groupOpt()}},
			{Type: sub, Name: "kick", Description: "Remove someone from a group", Options: []*discordgo.ApplicationCommandOption{
				{Type: user, Name: "user", Description: "Who to remove", Required: true}, groupOpt(),
			}},
			{Type: sub, Name: "role", Description: "Make someone an admin or a member (owner only)", Options: []*discordgo.ApplicationCommandOption{
				{Type: user, Name: "user", Description: "Whose role to change", Required: true},
				{Type: str, Name: "role", Description: "Their new role", Required: true, Choices: []*discordgo.ApplicationCommandOptionChoice{
					{Name: "Admin: can invite, remove members, and change settings", Value: string(storage.Admin)},
					{Name: "Member", Value: string(storage.Member)},
				}},
				groupOpt(),
			}},
			{Type: sub, Name: "settings", Description: "See or change a group's settings", Options: []*discordgo.ApplicationCommandOption{
				groupOpt(),
				{Type: str, Name: "invites", Description: "Who can invite people", Choices: []*discordgo.ApplicationCommandOptionChoice{
					{Name: "Only admins", Value: storage.InvitesAdmins},
					{Name: "Any member", Value: storage.InvitesAnyone},
				}},
				{Type: str, Name: "timezone", Description: "The group's time zone, for shows that only have an air date", Autocomplete: true},
				{Type: discordgo.ApplicationCommandOptionChannel, Name: "channel", Description: "A channel here where members can choose to get alerts (with /notify-me)",
					ChannelTypes: []discordgo.ChannelType{discordgo.ChannelTypeGuildText, discordgo.ChannelTypeGuildNews}},
				{Type: discordgo.ApplicationCommandOptionBoolean, Name: "no_channel", Description: "Stop posting the group's alerts in a channel"},
			}},
			{Type: sub, Name: "rename", Description: "Rename a group (owner only)", Options: []*discordgo.ApplicationCommandOption{nameOpt, groupOpt()}},
			{Type: sub, Name: "transfer", Description: "Hand a group to another member (owner only)", Options: []*discordgo.ApplicationCommandOption{
				{Type: user, Name: "user", Description: "The new owner", Required: true}, groupOpt(),
			}},
			{Type: sub, Name: "delete", Description: "Delete a group and its lists (owner only)", Options: []*discordgo.ApplicationCommandOption{groupOpt()}},
			{Type: sub, Name: "list", Description: "See the groups you're in"},
			{Type: sub, Name: "use", Description: "Choose your active list: a group's, or the one where you are", Options: []*discordgo.ApplicationCommandOption{
				{Type: str, Name: "group", Description: "A group, or \"This server's list\" / \"Your own list\"", Required: true, Autocomplete: true},
			}},
		},
	}
}
