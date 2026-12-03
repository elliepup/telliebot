package bot

import (
	"strconv"
	"strings"
	"testing"

	"github.com/elliepup/telliebot/internal/storage"
)

// A handler checks the role it loaded, then storage checks again as it
// writes. Here the role changes in between: Nick's second transfer still
// thinks he's the owner.
func TestTransferWithAStaleRole(t *testing.T) {
	tb := newTestBot(t)
	id := familyWithSam(t, tb)
	joinViaButton(t, tb, nick, eve, strconv.FormatInt(id, 10))
	tb.store.SetRole(ctx, id, nick.ID, eve.ID, storage.Admin)
	ms, _ := tb.store.GroupsOf(ctx, nick.ID)
	stale := ms[0] // Nick, as owner

	mustContain(t, tb.groupTransfer(ctx, nick, stale, cmd("transfer", "user", sam.ID)), "now owns")
	r := tb.groupTransfer(ctx, nick, stale, cmd("transfer", "user", eve.ID))
	mustContain(t, r, "just changed, so nothing was changed")
	if role, _ := tb.store.RoleIn(ctx, id, sam.ID); role != storage.Owner {
		t.Errorf("Sam should still own it: %q", role)
	}
	mustContain(t, tb.groupRole(ctx, nick, stale, cmd("role", "user", eve.ID, "role", "member")), "just changed")
	// Only the owner can remove an admin, and Nick isn't the owner any more.
	mustContain(t, tb.groupRename(ctx, nick, stale, cmd("rename", "name", "Mine")), "just changed")
	mustContain(t, tb.groupKick(ctx, nick, stale, cmd("kick", "user", eve.ID)), "just changed")
	if g, _ := tb.store.Group(ctx, id); g.Name != "Family" || g.Members != 3 {
		t.Errorf("changed: %+v", g)
	}
}

// A delete confirmation from before a transfer no longer deletes.
func TestOldDeleteConfirmation(t *testing.T) {
	tb := newTestBot(t)
	id := familyWithSam(t, tb)
	gid := strconv.FormatInt(id, 10)
	prompt := tb.groupCommand(ctx, nick, cmd("delete", "group", gid))
	tb.groupCommand(ctx, nick, cmd("transfer", "user", sam.ID, "group", gid))

	r := tb.groupButton(ctx, nick, groupDeletePrefix+gid, prompt.Embed)
	if !strings.Contains(replyText(r), "Only the owner") {
		t.Errorf("got %q", replyText(r))
	}
	if _, err := tb.store.Group(ctx, id); err != nil {
		t.Errorf("group was deleted: %v", err)
	}

	// Sam, the owner now, can; a second click finds it gone.
	r = tb.groupButton(ctx, sam, groupDeletePrefix+gid, prompt.Embed)
	mustContain(t, r, "Deleted Family")
	mustContain(t, tb.groupButton(ctx, sam, groupDeletePrefix+gid, prompt.Embed), "no longer exists")
}

func TestGroupVotesAreForMembers(t *testing.T) {
	tb := newTestBot(t)
	id := familyWithSam(t, tb)
	group := &vote{scope: storage.GroupScope(id)}
	server := &vote{scope: "guild:1"}

	if deny := tb.voteDeny(group, inGuild(sam)); deny != "" {
		t.Errorf("member: %q", deny)
	}
	if deny := tb.voteDeny(group, inGuild(eve)); !strings.Contains(deny, "you're not in that group") {
		t.Errorf("non-member: %q", deny)
	}
	if deny := tb.voteDeny(server, inGuild(eve)); deny != "" {
		t.Errorf("anyone votes on a server's list: %q", deny)
	}
	tb.store.DeleteGroup(ctx, id, nick.ID)
	if deny := tb.voteDeny(group, inGuild(sam)); !strings.Contains(deny, "no longer exists") {
		t.Errorf("deleted group: %q", deny)
	}
}
