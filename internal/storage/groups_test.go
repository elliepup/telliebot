package storage

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

var t0 = time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)

func mustGroup(t *testing.T, s *Store, name, owner string) Group {
	t.Helper()
	g, err := s.CreateGroup(ctx, name, owner)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func invite(t *testing.T, s *Store, g Group, code, invitee string, uses int) {
	t.Helper()
	err := s.CreateInvite(ctx, Invite{Code: code, GroupID: g.ID, InviterID: g.OwnerID, InviteeID: invitee, UsesLeft: uses, ExpiresAt: t0.Add(24 * time.Hour)}, t0)
	if err != nil {
		t.Fatal(err)
	}
}

func TestCreateGroupAndMembership(t *testing.T) {
	s := newStore(t)
	g := mustGroup(t, s, "Family", "owner")
	if g.Members != 1 || g.Invites != InvitesAdmins || g.OwnerID != "owner" {
		t.Errorf("new group: %+v", g)
	}
	if r, err := s.RoleIn(ctx, g.ID, "owner"); err != nil || r != Owner {
		t.Errorf("owner role: %v %v", r, err)
	}
	if _, err := s.RoleIn(ctx, g.ID, "stranger"); !errors.Is(err, ErrNotMember) {
		t.Errorf("stranger: %v", err)
	}
	got, err := s.Group(ctx, g.ID)
	if err != nil || got.Name != "Family" {
		t.Errorf("Group: %+v %v", got, err)
	}
	if _, err := s.Group(ctx, 999); !errors.Is(err, ErrNoGroup) {
		t.Errorf("missing group: %v", err)
	}
	if GroupScope(g.ID) != fmt.Sprintf("group:%d", g.ID) {
		t.Errorf("scope: %s", GroupScope(g.ID))
	}
}

func TestGroupLimitPerUser(t *testing.T) {
	s := newStore(t)
	for n := 0; n < MaxGroupsPerUser; n++ {
		mustGroup(t, s, fmt.Sprint(n), "u")
	}
	if _, err := s.CreateGroup(ctx, "one more", "u"); !errors.Is(err, ErrTooManyGroups) {
		t.Errorf("creating past the limit: %v", err)
	}

	other := mustGroup(t, s, "Other", "o")
	invite(t, s, other, "CODE", "", 5)
	if _, err := s.RedeemInvite(ctx, "CODE", "u", t0); !errors.Is(err, ErrTooManyGroups) {
		t.Errorf("joining past the limit: %v", err)
	}
	if inv, _ := s.Invite(ctx, "CODE"); inv.UsesLeft != 5 {
		t.Errorf("a failed join shouldn't use up the invite: %d left", inv.UsesLeft)
	}
}

func TestPersonalInvite(t *testing.T) {
	s := newStore(t)
	g := mustGroup(t, s, "Family", "owner")
	invite(t, s, g, "SAM", "sam", 1)

	if _, err := s.RedeemInvite(ctx, "SAM", "eve", t0); !errors.Is(err, ErrInviteNotForYou) {
		t.Errorf("someone else: %v", err)
	}
	joined, err := s.RedeemInvite(ctx, "SAM", "sam", t0)
	if err != nil || joined.Members != 2 || joined.Name != "Family" {
		t.Fatalf("join: %+v %v", joined, err)
	}
	if r, _ := s.RoleIn(ctx, g.ID, "sam"); r != Member {
		t.Errorf("joiners are members, got %q", r)
	}
	if _, err := s.RedeemInvite(ctx, "SAM", "sam", t0); !errors.Is(err, ErrInviteInvalid) && !errors.Is(err, ErrAlreadyMember) {
		t.Errorf("reuse: %v", err)
	}
}

func TestCodeInvite(t *testing.T) {
	s := newStore(t)
	g := mustGroup(t, s, "Friends", "owner")
	invite(t, s, g, "OPEN", "", 2)

	if _, err := s.RedeemInvite(ctx, "OPEN", "a", t0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RedeemInvite(ctx, "OPEN", "a", t0); !errors.Is(err, ErrAlreadyMember) {
		t.Errorf("joining twice: %v", err)
	}
	if _, err := s.RedeemInvite(ctx, "OPEN", "b", t0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RedeemInvite(ctx, "OPEN", "c", t0); !errors.Is(err, ErrInviteInvalid) {
		t.Errorf("used up: %v", err)
	}
	if _, err := s.RedeemInvite(ctx, "NOPE", "c", t0); !errors.Is(err, ErrInviteInvalid) {
		t.Errorf("unknown code: %v", err)
	}
}

func TestInviteExpiry(t *testing.T) {
	s := newStore(t)
	g := mustGroup(t, s, "Friends", "owner")
	invite(t, s, g, "OPEN", "", 5)
	if _, err := s.RedeemInvite(ctx, "OPEN", "a", t0.Add(24*time.Hour)); !errors.Is(err, ErrInviteInvalid) {
		t.Errorf("expired: %v", err)
	}
}

func TestOpenInviteLimitAndCleanup(t *testing.T) {
	s := newStore(t)
	g := mustGroup(t, s, "Friends", "owner")
	for n := 0; n < MaxOpenInvites; n++ {
		invite(t, s, g, fmt.Sprint("C", n), "", 1)
	}
	err := s.CreateInvite(ctx, Invite{Code: "X", GroupID: g.ID, UsesLeft: 1, ExpiresAt: t0.Add(time.Hour)}, t0)
	if !errors.Is(err, ErrTooManyInvites) {
		t.Errorf("past the limit: %v", err)
	}
	// Once they've expired they don't count, and are cleaned up.
	later := t0.Add(25 * time.Hour)
	if err := s.CreateInvite(ctx, Invite{Code: "X", GroupID: g.ID, UsesLeft: 1, ExpiresAt: later.Add(time.Hour)}, later); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Invite(ctx, "C0"); !errors.Is(err, ErrInviteInvalid) {
		t.Errorf("expired invites should be cleaned up: %v", err)
	}
}

func TestGroupFull(t *testing.T) {
	s := newStore(t)
	g := mustGroup(t, s, "Big", "owner")
	invite(t, s, g, "OPEN", "", MaxMembers+5)
	for n := 1; n < MaxMembers; n++ {
		if _, err := s.RedeemInvite(ctx, "OPEN", fmt.Sprint("u", n), t0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.RedeemInvite(ctx, "OPEN", "late", t0); !errors.Is(err, ErrGroupFull) {
		t.Errorf("full: %v", err)
	}
}

func TestDeclineInvite(t *testing.T) {
	s := newStore(t)
	g := mustGroup(t, s, "Family", "owner")
	invite(t, s, g, "SAM", "sam", 1)
	if _, err := s.DeclineInvite(ctx, "SAM", "eve"); !errors.Is(err, ErrInviteNotForYou) {
		t.Errorf("someone else: %v", err)
	}
	if inv, err := s.DeclineInvite(ctx, "SAM", "sam"); err != nil || inv.GroupID != g.ID {
		t.Fatalf("decline: %+v %v", inv, err)
	}
	if _, err := s.RedeemInvite(ctx, "SAM", "sam", t0); !errors.Is(err, ErrInviteInvalid) {
		t.Errorf("declined invite still works: %v", err)
	}
}

func TestRolesAndTransfer(t *testing.T) {
	s := newStore(t)
	g := mustGroup(t, s, "Family", "owner")
	invite(t, s, g, "OPEN", "", 5)
	s.RedeemInvite(ctx, "OPEN", "a", t0)
	s.RedeemInvite(ctx, "OPEN", "b", t0.Add(time.Minute))

	if err := s.SetRole(ctx, g.ID, "owner", "b", Admin); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRole(ctx, g.ID, "owner", "owner", Member); !errors.Is(err, ErrNotMember) {
		t.Errorf("SetRole mustn't demote the owner: %v", err)
	}
	if err := s.SetRole(ctx, g.ID, "owner", "a", Owner); err == nil {
		t.Error("SetRole mustn't make owners")
	}
	ms, _ := s.Members(ctx, g.ID)
	if len(ms) != 3 || ms[0].UserID != "owner" || ms[1].UserID != "b" || ms[2].UserID != "a" {
		t.Errorf("members should be owner, admins, members: %+v", ms)
	}

	if err := s.TransferOwnership(ctx, g.ID, "owner", "a"); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.RoleIn(ctx, g.ID, "a"); r != Owner {
		t.Errorf("new owner: %q", r)
	}
	if r, _ := s.RoleIn(ctx, g.ID, "owner"); r != Admin {
		t.Errorf("old owner should become an admin: %q", r)
	}
	if got, _ := s.Group(ctx, g.ID); got.OwnerID != "a" {
		t.Errorf("owner_id: %q", got.OwnerID)
	}
	if err := s.TransferOwnership(ctx, g.ID, "a", "stranger"); !errors.Is(err, ErrNotMember) {
		t.Errorf("to a non-member: %v", err)
	}
}

func TestRemoveMemberDropsTheirFollows(t *testing.T) {
	s := newStore(t)
	mustSave(t, s, frieren)
	g := mustGroup(t, s, "Family", "owner")
	invite(t, s, g, "OPEN", "", 5)
	s.RedeemInvite(ctx, "OPEN", "a", t0)
	scope := GroupScope(g.ID)
	s.Follow(ctx, scope, frieren.ID, "a")
	s.Follow(ctx, scope, frieren.ID, "owner")
	s.AddToWatchlist(ctx, scope, frieren.ID, "a")

	if err := s.RemoveMember(ctx, g.ID, "a", "a"); err != nil {
		t.Fatal(err)
	}
	if f, _ := s.Followers(ctx, scope, frieren.ID); len(f) != 1 || f[0] != "owner" {
		t.Errorf("only the removed member's follows go: %v", f)
	}
	if ok, _ := s.InWatchlist(ctx, scope, frieren.ID); !ok {
		t.Error("what they saved stays")
	}
	if err := s.RemoveMember(ctx, g.ID, "owner", "owner"); err == nil {
		t.Error("the owner can't be removed")
	}
	if err := s.RemoveMember(ctx, g.ID, "owner", "a"); !errors.Is(err, ErrNotMember) {
		t.Errorf("twice: %v", err)
	}
}

func TestGroupsOfAndSettings(t *testing.T) {
	s := newStore(t)
	b := mustGroup(t, s, "beta", "u")
	a := mustGroup(t, s, "Alpha", "other")
	invite(t, s, a, "OPEN", "", 5)
	s.RedeemInvite(ctx, "OPEN", "u", t0)

	gs, err := s.GroupsOf(ctx, "u")
	if err != nil || len(gs) != 2 || gs[0].Name != "Alpha" || gs[0].Role != Member || gs[1].Name != "beta" || gs[1].Role != Owner {
		t.Fatalf("GroupsOf: %+v %v", gs, err)
	}
	if gs[0].Members != 2 {
		t.Errorf("member count: %d", gs[0].Members)
	}

	if err := s.RenameGroup(ctx, b.ID, "u", "Beta Team"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetInvitePolicy(ctx, b.ID, "u", InvitesAnyone); err != nil {
		t.Fatal(err)
	}
	if err := s.SetInvitePolicy(ctx, b.ID, "u", "everyone"); err == nil {
		t.Error("unknown policy accepted")
	}
	if got, _ := s.Group(ctx, b.ID); got.Name != "Beta Team" || got.Invites != InvitesAnyone {
		t.Errorf("after update: %+v", got)
	}
	if err := s.RenameGroup(ctx, 999, "u", "x"); !errors.Is(err, ErrNoGroup) {
		t.Errorf("missing group: %v", err)
	}
}

func TestDeleteGroup(t *testing.T) {
	s := newStore(t)
	mustSave(t, s, frieren, matrix)
	g := mustGroup(t, s, "Family", "owner")
	keep := mustGroup(t, s, "Keep", "owner")
	invite(t, s, g, "OPEN", "", 5)
	scope := GroupScope(g.ID)
	s.AddToWatchlist(ctx, scope, frieren.ID, "owner")
	s.AddToWatchlist(ctx, scope, matrix.ID, "owner")
	s.MarkSeen(ctx, scope, matrix.ID, "owner")
	s.Follow(ctx, scope, frieren.ID, "owner")
	s.SetTimezone(ctx, scope, "Europe/Berlin")
	s.AddToWatchlist(ctx, GroupScope(keep.ID), frieren.ID, "owner")

	saved, follows, err := s.GroupStats(ctx, g.ID)
	if err != nil || saved != 1 || follows != 1 {
		t.Errorf("stats: %d saved, %d follows, %v", saved, follows, err)
	}
	if err := s.DeleteGroup(ctx, g.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Group(ctx, g.ID); !errors.Is(err, ErrNoGroup) {
		t.Errorf("group remains: %v", err)
	}
	if _, err := s.RoleIn(ctx, g.ID, "owner"); !errors.Is(err, ErrNotMember) {
		t.Errorf("members remain: %v", err)
	}
	if _, err := s.Invite(ctx, "OPEN"); !errors.Is(err, ErrInviteInvalid) {
		t.Errorf("invites remain: %v", err)
	}
	if seen, _ := s.SeenKeys(ctx, scope); len(seen) != 0 {
		t.Errorf("seen list remains: %v", seen)
	}
	if f, _ := s.Followed(ctx, scope, ""); len(f) != 0 {
		t.Errorf("follows remain: %v", f)
	}
	if st, _ := s.Settings(ctx, scope); st != (Settings{}) {
		t.Errorf("settings remain: %+v", st)
	}
	if ok, _ := s.InWatchlist(ctx, GroupScope(keep.ID), frieren.ID); !ok {
		t.Error("other groups' lists are untouched")
	}
	if err := s.DeleteGroup(ctx, g.ID, "owner"); !errors.Is(err, ErrNoGroup) {
		t.Errorf("twice: %v", err)
	}
}

func TestActiveList(t *testing.T) {
	s := newStore(t)
	g := mustGroup(t, s, "Family", "owner")
	invite(t, s, g, "OPEN", "", 5)
	s.RedeemInvite(ctx, "OPEN", "a", t0)

	if got, err := s.ActiveList(ctx, "a"); err != nil || got != "" {
		t.Errorf("unset: %q %v", got, err)
	}
	s.SetActiveList(ctx, "a", GroupScope(g.ID))
	s.SetActiveList(ctx, "owner", GroupScope(g.ID))
	if got, _ := s.ActiveList(ctx, "a"); got != GroupScope(g.ID) {
		t.Errorf("set: %q", got)
	}

	// Leaving resets your active list if it was that group.
	s.RemoveMember(ctx, g.ID, "a", "a")
	if got, _ := s.ActiveList(ctx, "a"); got != "" {
		t.Errorf("after leaving: %q", got)
	}
	// Deleting resets it for everyone.
	s.DeleteGroup(ctx, g.ID, "owner")
	if got, _ := s.ActiveList(ctx, "owner"); got != "" {
		t.Errorf("after deleting: %q", got)
	}
}

func TestFollowersByScope(t *testing.T) {
	s := newStore(t)
	mustSave(t, s, frieren)
	s.Follow(ctx, "group:1", frieren.ID, "a")
	s.Follow(ctx, "group:1", frieren.ID, "b")
	s.Follow(ctx, "guild:9", frieren.ID, "c")
	got, err := s.FollowersByScope(ctx, frieren.ID)
	if err != nil || len(got) != 2 || len(got["group:1"]) != 2 || got["guild:9"][0] != "c" {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestGroupWritesCheckTheActorsRole(t *testing.T) {
	s := newStore(t)
	g := mustGroup(t, s, "Family", "owner")
	invite(t, s, g, "OPEN", "", 5)
	s.RedeemInvite(ctx, "OPEN", "admin", t0)
	s.RedeemInvite(ctx, "OPEN", "a", t0)
	s.RedeemInvite(ctx, "OPEN", "b", t0)
	s.RedeemInvite(ctx, "OPEN", "admin2", t0)
	s.SetRole(ctx, g.ID, "owner", "admin", Admin)
	s.SetRole(ctx, g.ID, "owner", "admin2", Admin)

	notAllowed := map[string]error{
		"member sets a role":   s.SetRole(ctx, g.ID, "a", "b", Admin),
		"admin sets a role":    s.SetRole(ctx, g.ID, "admin", "b", Admin),
		"admin transfers":      s.TransferOwnership(ctx, g.ID, "admin", "a"),
		"admin renames":        s.RenameGroup(ctx, g.ID, "admin", "x"),
		"admin deletes":        s.DeleteGroup(ctx, g.ID, "admin"),
		"member sets invites":  s.SetInvitePolicy(ctx, g.ID, "a", InvitesAnyone),
		"member kicks":         s.RemoveMember(ctx, g.ID, "a", "b"),
		"admin kicks an admin": s.RemoveMember(ctx, g.ID, "admin", "admin2"),
		"stranger renames":     s.RenameGroup(ctx, g.ID, "stranger", "x"),
		"stranger kicks":       s.RemoveMember(ctx, g.ID, "stranger", "a"),
	}
	for name, err := range notAllowed {
		if !errors.Is(err, ErrNotAllowed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got, _ := s.Group(ctx, g.ID); got.Name != "Family" || got.OwnerID != "owner" || got.Members != 5 {
		t.Errorf("changed: %+v", got)
	}

	if err := s.SetInvitePolicy(ctx, g.ID, "admin", InvitesAnyone); err != nil {
		t.Errorf("admins can set invites: %v", err)
	}
	if err := s.RemoveMember(ctx, g.ID, "admin", "b"); err != nil {
		t.Errorf("admins can kick members: %v", err)
	}
}

// Two transfers at once both pass the handler's role check. Only the first
// may happen: after it, the old owner is an admin.
func TestTwoTransfersAtOnce(t *testing.T) {
	s := newStore(t)
	g := mustGroup(t, s, "Family", "owner")
	invite(t, s, g, "OPEN", "", 5)
	s.RedeemInvite(ctx, "OPEN", "a", t0)
	s.RedeemInvite(ctx, "OPEN", "b", t0)

	if err := s.TransferOwnership(ctx, g.ID, "owner", "a"); err != nil {
		t.Fatal(err)
	}
	if err := s.TransferOwnership(ctx, g.ID, "owner", "b"); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("second transfer: %v", err)
	}
	if err := s.DeleteGroup(ctx, g.ID, "owner"); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("delete by the old owner: %v", err)
	}
	ms, _ := s.Members(ctx, g.ID)
	owners := 0
	for _, m := range ms {
		if m.Role == Owner {
			owners++
		}
	}
	if owners != 1 {
		t.Errorf("want one owner: %+v", ms)
	}
	if r, _ := s.RoleIn(ctx, g.ID, "a"); r != Owner {
		t.Errorf("a should own it: %q", r)
	}
}
