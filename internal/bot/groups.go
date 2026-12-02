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
	Content    string
	Components []discordgo.MessageComponent
	// Public replies are seen by the whole channel; the rest only by the
	// person who ran the command.
	Public bool
	// Mentions are the users the reply may ping. Nobody else is pinged.
	Mentions []string
	// Update replaces the message a button is on, instead of replying.
	Update bool
}

func private(format string, args ...any) groupReply {
	return groupReply{Content: fmt.Sprintf(format, args...)}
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
func canKick(by, target storage.Role) bool {
	switch by {
	case storage.Owner:
		return target != storage.Owner
	case storage.Admin:
		return target == storage.Member
	}
	return false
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
	a := groupArgs{sub: sub.Name, opts: map[string]*discordgo.ApplicationCommandInteractionDataOption{}}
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
	b.respondGroup(i, b.groupButton(ctx, actorOf(i), id))
}

func (b *Bot) respondGroup(i *discordgo.InteractionCreate, r groupReply) {
	data := &discordgo.InteractionResponseData{
		Content:         r.Content,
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

	m, reply, ok := b.chooseGroup(ctx, a, args.str("group"))
	if !ok {
		return reply
	}
	switch args.sub {
	case "invite":
		return b.groupInvite(ctx, a, m, args)
	case "leave":
		return b.groupLeave(ctx, a, m)
	case "members":
		return b.groupMembers(ctx, m)
	case "kick":
		return b.groupKick(ctx, a, m, args)
	case "role":
		return b.groupRole(ctx, a, m, args)
	case "settings":
		return b.groupSettings(ctx, m, args)
	case "rename":
		return b.groupRename(ctx, m, args)
	case "transfer":
		return b.groupTransfer(ctx, a, m, args)
	case "delete":
		return b.groupDeletePrompt(ctx, m)
	}
	return private("Unknown command.")
}

// chooseGroup finds the group a command is about. value is a group ID from
// autocomplete, or a typed name. With no value, a user in exactly one group
// gets that one.
func (b *Bot) chooseGroup(ctx context.Context, a actor, value string) (storage.Membership, groupReply, bool) {
	gs, err := b.store.GroupsOf(ctx, a.ID)
	if err != nil {
		slog.Error("list groups", "err", err)
		return storage.Membership{}, private(groupErrorMessage), false
	}
	if len(gs) == 0 {
		return storage.Membership{}, private("You're not in any groups yet. Make one with `/group create`."), false
	}
	value = strings.TrimSpace(value)
	if value == "" {
		if len(gs) == 1 {
			return gs[0], groupReply{}, true
		}
		return storage.Membership{}, private("You're in a few groups. Pick one with the `group` option."), false
	}
	if id, err := strconv.ParseInt(value, 10, 64); err == nil {
		for _, g := range gs {
			if g.ID == id {
				return g, groupReply{}, true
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
		return match[0], groupReply{}, true
	}
	return storage.Membership{}, private("You're not in a group called **%s**. Pick one from the list.", escape(value)), false
}

func (b *Bot) groupCreate(ctx context.Context, a actor, args groupArgs) groupReply {
	name, ok := cleanGroupName(args.str("name"))
	if !ok {
		return private("Group names need 1 to %d characters.", maxGroupNameLen)
	}
	g, err := b.store.CreateGroup(ctx, name, a.ID)
	if errors.Is(err, storage.ErrTooManyGroups) {
		return private("You're in %d groups already, which is the most you can be in. Leave one first.", storage.MaxGroupsPerUser)
	}
	if err != nil {
		slog.Error("create group", "err", err)
		return private(groupErrorMessage)
	}
	return private("🎉 Made **%s**. Invite people with `/group invite`.", escape(g.Name))
}

func (b *Bot) groupInvite(ctx context.Context, a actor, m storage.Membership, args groupArgs) groupReply {
	if !canInvite(m.Role, m.Invites) {
		return private("Only admins can invite people to **%s**.", escape(m.Name))
	}
	if m.Members >= storage.MaxMembers {
		return private("**%s** is full (%d members).", escape(m.Name), storage.MaxMembers)
	}
	inviteeID, invitee := args.user("user")
	if inviteeID != "" {
		if invitee != nil && invitee.Bot {
			return private("Bots can't join groups.")
		}
		if inviteeID == a.ID {
			return private("You're already in **%s**.", escape(m.Name))
		}
		if _, err := b.store.RoleIn(ctx, m.ID, inviteeID); err == nil {
			return private("<@%s> is already in **%s**.", inviteeID, escape(m.Name))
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
		return private("**%s** has %d open invites already. Wait for some to be used or expire.", escape(m.Name), storage.MaxOpenInvites)
	}
	if err != nil {
		slog.Error("create invite", "err", err)
		return private(groupErrorMessage)
	}

	expires := fmt.Sprintf("<t:%d:R>", inv.ExpiresAt.Unix())
	if inviteeID == "" {
		return private("🎟️ Invite code for **%s**: `%s`\nShare it with anyone: they join with `/group join code:%s`. It works %d times and expires %s.",
			escape(m.Name), inv.Code, inv.Code, inv.UsesLeft, expires)
	}
	return groupReply{
		Content: fmt.Sprintf("<@%s>, **%s** invited you to join **%s** 🎬\nGroups share a watchlist and new-episode pings. This invite expires %s.",
			inviteeID, escape(a.Name), escape(m.Name), expires),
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
			return private("%s", msg)
		}
		slog.Error("join group", "err", err)
		return private(groupErrorMessage)
	}
	return private("🎉 You joined **%s** (%d members).", escape(g.Name), g.Members)
}

func (b *Bot) groupLeave(ctx context.Context, a actor, m storage.Membership) groupReply {
	if m.Role == storage.Owner {
		if m.Members > 1 {
			return private("You own **%s**. Hand it to someone with `/group transfer` first, or delete it with `/group delete`.", escape(m.Name))
		}
		return b.groupDeletePrompt(ctx, m)
	}
	if err := b.store.RemoveMember(ctx, m.ID, a.ID); err != nil {
		slog.Error("leave group", "err", err)
		return private(groupErrorMessage)
	}
	return private("👋 You left **%s**.", escape(m.Name))
}

func (b *Bot) groupMembers(ctx context.Context, m storage.Membership) groupReply {
	ms, err := b.store.Members(ctx, m.ID)
	if err != nil {
		slog.Error("list members", "err", err)
		return private(groupErrorMessage)
	}
	lines := []string{fmt.Sprintf("**%s** · %d members · %s", escape(m.Name), len(ms), policyLabel(m.Invites))}
	for _, mem := range ms {
		switch mem.Role {
		case storage.Owner:
			lines = append(lines, "👑 <@"+mem.UserID+">")
		case storage.Admin:
			lines = append(lines, "🛡️ <@"+mem.UserID+"> (admin)")
		default:
			lines = append(lines, "• <@"+mem.UserID+">")
		}
	}
	return private("%s", strings.Join(lines, "\n"))
}

func (b *Bot) groupKick(ctx context.Context, a actor, m storage.Membership, args groupArgs) groupReply {
	target, _ := args.user("user")
	if target == a.ID {
		return private("To leave, use `/group leave`.")
	}
	r, err := b.store.RoleIn(ctx, m.ID, target)
	if errors.Is(err, storage.ErrNotMember) {
		return private("<@%s> isn't in **%s**.", target, escape(m.Name))
	} else if err != nil {
		slog.Error("look up member", "err", err)
		return private(groupErrorMessage)
	}
	if !canKick(m.Role, r) {
		switch {
		case r == storage.Owner:
			return private("The owner can't be removed from **%s**.", escape(m.Name))
		case m.Role == storage.Admin:
			return private("Only the owner can remove admins from **%s**.", escape(m.Name))
		}
		return private("Only admins can remove members from **%s**.", escape(m.Name))
	}
	if err := b.store.RemoveMember(ctx, m.ID, target); err != nil {
		slog.Error("remove member", "err", err)
		return private(groupErrorMessage)
	}
	return private("Removed <@%s> from **%s**.", target, escape(m.Name))
}

func (b *Bot) groupRole(ctx context.Context, a actor, m storage.Membership, args groupArgs) groupReply {
	if m.Role != storage.Owner {
		return private("Only the owner of **%s** can change roles.", escape(m.Name))
	}
	target, _ := args.user("user")
	if target == a.ID {
		return private("You're the owner. To hand that over, use `/group transfer`.")
	}
	role := storage.Role(args.str("role"))
	if role != storage.Admin && role != storage.Member {
		return private("Pick admin or member.")
	}
	if err := b.store.SetRole(ctx, m.ID, target, role); errors.Is(err, storage.ErrNotMember) {
		return private("<@%s> isn't in **%s**.", target, escape(m.Name))
	} else if err != nil {
		slog.Error("set role", "err", err)
		return private(groupErrorMessage)
	}
	article := "a"
	if role == storage.Admin {
		article = "an"
	}
	return private("<@%s> is now %s %s of **%s**.", target, article, roleLabel(role), escape(m.Name))
}

func (b *Bot) groupSettings(ctx context.Context, m storage.Membership, args groupArgs) groupReply {
	tz, hasTZ := args.opts["timezone"]
	if (args.str("invites") != "" || hasTZ) && !canManage(m.Role) {
		return private("Only admins can change **%s**'s settings.", escape(m.Name))
	}
	scope := storage.GroupScope(m.ID)
	if hasTZ {
		// Check it before saving anything, so a typo changes nothing.
		zone := strings.TrimSpace(tz.StringValue())
		if strings.EqualFold(zone, "UTC") {
			zone = ""
		} else if _, err := time.LoadLocation(zone); err != nil || zone == "" || zone == "Local" {
			return private("I don't know the time zone %q, so nothing was changed. Pick one from the list, like `America/New_York`.", zone)
		}
		if err := b.store.SetTimezone(ctx, scope, zone); err != nil {
			slog.Error("set timezone", "err", err)
			return private(groupErrorMessage)
		}
	}
	if policy := args.str("invites"); policy != "" {
		if err := b.store.SetInvitePolicy(ctx, m.ID, policy); err != nil {
			slog.Error("set invite policy", "err", err)
			return private(groupErrorMessage)
		}
		m.Invites = policy
	}
	st, err := b.store.Settings(ctx, scope)
	if err != nil {
		slog.Warn("load settings", "err", err)
	}
	zone := st.Timezone
	if zone == "" {
		zone = "UTC"
	}
	return private("⚙️ **%s**\nOwner: <@%s>\nMembers: %d of %d\nInvites: %s\nTime zone: %s (shows that only have an air date are announced at noon here)\nNew-episode pings: by DM to each follower",
		escape(m.Name), m.OwnerID, m.Members, storage.MaxMembers, policyLabel(m.Invites), zone)
}

func (b *Bot) groupRename(ctx context.Context, m storage.Membership, args groupArgs) groupReply {
	if m.Role != storage.Owner {
		return private("Only the owner can rename **%s**.", escape(m.Name))
	}
	name, ok := cleanGroupName(args.str("name"))
	if !ok {
		return private("Group names need 1 to %d characters.", maxGroupNameLen)
	}
	if err := b.store.RenameGroup(ctx, m.ID, name); err != nil {
		slog.Error("rename group", "err", err)
		return private(groupErrorMessage)
	}
	return private("✏️ **%s** is now **%s**.", escape(m.Name), escape(name))
}

func (b *Bot) groupTransfer(ctx context.Context, a actor, m storage.Membership, args groupArgs) groupReply {
	if m.Role != storage.Owner {
		return private("Only the owner can hand over **%s**.", escape(m.Name))
	}
	target, _ := args.user("user")
	if target == a.ID {
		return private("You already own **%s**.", escape(m.Name))
	}
	if err := b.store.TransferOwnership(ctx, m.ID, target); errors.Is(err, storage.ErrNotMember) {
		return private("<@%s> isn't in **%s**. Invite them first.", target, escape(m.Name))
	} else if err != nil {
		slog.Error("transfer group", "err", err)
		return private(groupErrorMessage)
	}
	return private("👑 <@%s> now owns **%s**. You're an admin.", target, escape(m.Name))
}

func (b *Bot) groupDeletePrompt(ctx context.Context, m storage.Membership) groupReply {
	if m.Role != storage.Owner {
		return private("Only the owner can delete **%s**.", escape(m.Name))
	}
	saved, follows, err := b.store.GroupStats(ctx, m.ID)
	if err != nil {
		slog.Error("group stats", "err", err)
		return private(groupErrorMessage)
	}
	return groupReply{
		Content: fmt.Sprintf("Delete **%s**? Its %s and %s go with it, for all %s. This can't be undone.",
			escape(m.Name), plural(saved, "saved title"), plural(follows, "follow"), plural(m.Members, "member")),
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
		return private(groupErrorMessage)
	}
	if len(gs) == 0 {
		return private("You're not in any groups yet. Make one with `/group create`, or join one with `/group join`.")
	}
	lines := []string{"**Your groups**"}
	for _, g := range gs {
		lines = append(lines, fmt.Sprintf("• **%s** · %s · %s", escape(g.Name), roleLabel(g.Role), plural(g.Members, "member")))
	}
	return private("%s", strings.Join(lines, "\n"))
}

// groupUse sets the user's active list: a group, or the default.
func (b *Bot) groupUse(ctx context.Context, a actor, value string) groupReply {
	value = strings.TrimSpace(value)
	if value == "" || strings.EqualFold(value, defaultListValue) {
		if err := b.store.SetActiveList(ctx, a.ID, ""); err != nil {
			slog.Error("set active list", "err", err)
			return private(groupErrorMessage)
		}
		return private("Your active list is back to the list where you are: the server's in a server, your own in DMs.")
	}
	m, reply, ok := b.chooseGroup(ctx, a, value)
	if !ok {
		return reply
	}
	if err := b.store.SetActiveList(ctx, a.ID, storage.GroupScope(m.ID)); err != nil {
		slog.Error("set active list", "err", err)
		return private(groupErrorMessage)
	}
	return private("👥 Your active list is now **%s**, everywhere. `/pick`, `/vote`, `/watchlist`, `/follow`, `/schedule`, and `/search` use it unless you choose another with their `list` option.", escape(m.Name))
}

// groupButton handles a click on an invite or delete-confirmation button.
func (b *Bot) groupButton(ctx context.Context, a actor, id string) groupReply {
	switch {
	case strings.HasPrefix(id, groupJoinPrefix):
		code := strings.TrimPrefix(id, groupJoinPrefix)
		g, err := b.store.RedeemInvite(ctx, code, a.ID, b.now())
		switch {
		case err == nil:
			return groupReply{Content: fmt.Sprintf("✅ <@%s> joined **%s**.", a.ID, escape(g.Name)), Update: true}
		case errors.Is(err, storage.ErrInviteInvalid), errors.Is(err, storage.ErrNoGroup):
			return groupReply{Content: "This invite has expired.", Update: true}
		}
		if msg := joinError(err, g); msg != "" {
			return private("%s", msg)
		}
		slog.Error("join group", "err", err)
		return private(groupErrorMessage)

	case strings.HasPrefix(id, groupDeclinePrefix):
		code := strings.TrimPrefix(id, groupDeclinePrefix)
		inv, err := b.store.DeclineInvite(ctx, code, a.ID)
		switch {
		case err == nil:
			name := "the group"
			if g, err := b.store.Group(ctx, inv.GroupID); err == nil {
				name = "**" + escape(g.Name) + "**"
			}
			return groupReply{Content: fmt.Sprintf("<@%s> declined the invite to %s.", a.ID, name), Update: true}
		case errors.Is(err, storage.ErrInviteNotForYou):
			return private("This invite is for someone else.")
		case errors.Is(err, storage.ErrInviteInvalid):
			return groupReply{Content: "This invite has expired.", Update: true}
		}
		slog.Error("decline invite", "err", err)
		return private(groupErrorMessage)

	case strings.HasPrefix(id, groupDeletePrefix):
		gid, err := strconv.ParseInt(strings.TrimPrefix(id, groupDeletePrefix), 10, 64)
		if err != nil {
			return private(groupErrorMessage)
		}
		// Check again: ownership may have changed since the prompt.
		if r, err := b.store.RoleIn(ctx, gid, a.ID); err != nil || r != storage.Owner {
			return groupReply{Content: "Only the owner can delete this group.", Update: true}
		}
		g, err := b.store.Group(ctx, gid)
		if err == nil {
			err = b.store.DeleteGroup(ctx, gid)
		}
		if err != nil {
			slog.Error("delete group", "err", err)
			return groupReply{Content: groupErrorMessage, Update: true}
		}
		return groupReply{Content: fmt.Sprintf("🗑️ Deleted **%s**.", escape(g.Name)), Update: true}

	case id == groupCancelID:
		return groupReply{Content: "Cancelled. Nothing was deleted.", Update: true}
	}
	return private("Unknown button.")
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
