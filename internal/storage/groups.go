package storage

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"
)

// Role is a member's role in a group.
type Role string

const (
	Owner  Role = "owner"
	Admin  Role = "admin"
	Member Role = "member"
)

// Who can invite people to a group.
const (
	InvitesAdmins = "admins"
	InvitesAnyone = "anyone"
)

// Limits on groups, enforced when members join and invites are made.
const (
	MaxGroupsPerUser = 10
	MaxMembers       = 50
	MaxOpenInvites   = 20
)

var (
	ErrNoGroup         = errors.New("no such group")
	ErrNotMember       = errors.New("not a member")
	ErrAlreadyMember   = errors.New("already a member")
	ErrTooManyGroups   = errors.New("in too many groups")
	ErrGroupFull       = errors.New("group is full")
	ErrTooManyInvites  = errors.New("too many open invites")
	ErrInviteInvalid   = errors.New("invite expired or used up")
	ErrInviteNotForYou = errors.New("invite is for someone else")
	// ErrNotAllowed means the person's current role doesn't allow a change.
	// Callers check roles first to explain why; this catches a role that
	// changed in between, like two transfers at once.
	ErrNotAllowed = errors.New("role doesn't allow this")
)

// GroupScope is the list scope of a group.
func GroupScope(id int64) string { return "group:" + strconv.FormatInt(id, 10) }

// Group is a group and how many members it has.
type Group struct {
	ID        int64
	Name      string
	OwnerID   string
	Invites   string // InvitesAdmins or InvitesAnyone
	CreatedAt time.Time
	Members   int
}

// Membership is a group as seen by one of its members.
type Membership struct {
	Group
	Role Role
}

// GroupMember is one member of a group.
type GroupMember struct {
	UserID   string
	Role     Role
	JoinedAt time.Time
}

// Invite is an invitation to a group.
type Invite struct {
	Code      string
	GroupID   int64
	InviterID string
	// InviteeID is who it's for, or "" for a code anyone can use.
	InviteeID string
	UsesLeft  int
	ExpiresAt time.Time
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func groupCount(ctx context.Context, q querier, userID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM group_members WHERE user_id = ?`, userID).Scan(&n)
	return n, err
}

// CreateGroup makes a group owned by ownerID.
func (s *Store) CreateGroup(ctx context.Context, name, ownerID string) (Group, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Group{}, err
	}
	defer tx.Rollback()

	if n, err := groupCount(ctx, tx, ownerID); err != nil {
		return Group{}, err
	} else if n >= MaxGroupsPerUser {
		return Group{}, ErrTooManyGroups
	}
	now := s.now()
	res, err := tx.ExecContext(ctx, `INSERT INTO groups (name, owner_id, created_at) VALUES (?, ?, ?)`, name, ownerID, now.Unix())
	if err != nil {
		return Group{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Group{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO group_members (group_id, user_id, role, joined_at) VALUES (?, ?, ?, ?)`,
		id, ownerID, Owner, now.Unix()); err != nil {
		return Group{}, err
	}
	g := Group{ID: id, Name: name, OwnerID: ownerID, Invites: InvitesAdmins, CreatedAt: time.Unix(now.Unix(), 0), Members: 1}
	return g, tx.Commit()
}

const groupColumns = `g.id, g.name, g.owner_id, g.invites, g.created_at,
	(SELECT COUNT(*) FROM group_members c WHERE c.group_id = g.id)`

func scanGroup(row scanner, extra ...any) (Group, error) {
	var (
		g       Group
		created int64
	)
	dest := append([]any{&g.ID, &g.Name, &g.OwnerID, &g.Invites, &created, &g.Members}, extra...)
	if err := row.Scan(dest...); err != nil {
		return Group{}, err
	}
	g.CreatedAt = time.Unix(created, 0)
	return g, nil
}

// Group returns a group by ID, or ErrNoGroup.
func (s *Store) Group(ctx context.Context, id int64) (Group, error) {
	g, err := scanGroup(s.db.QueryRowContext(ctx, `SELECT `+groupColumns+` FROM groups g WHERE g.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Group{}, ErrNoGroup
	}
	return g, err
}

// GroupsOf returns the groups a user is in, by name.
func (s *Store) GroupsOf(ctx context.Context, userID string) ([]Membership, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+groupColumns+`, m.role FROM groups g
		JOIN group_members m ON m.group_id = g.id
		WHERE m.user_id = ?
		ORDER BY g.name COLLATE NOCASE, g.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Membership
	for rows.Next() {
		var m Membership
		if m.Group, err = scanGroup(rows, &m.Role); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// RoleIn returns a user's role in a group, or ErrNotMember.
func (s *Store) RoleIn(ctx context.Context, groupID int64, userID string) (Role, error) {
	var r Role
	err := s.db.QueryRowContext(ctx, `SELECT role FROM group_members WHERE group_id = ? AND user_id = ?`, groupID, userID).Scan(&r)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotMember
	}
	return r, err
}

// Members returns a group's members: the owner, then admins, then members,
// each in the order they joined.
func (s *Store) Members(ctx context.Context, groupID int64) ([]GroupMember, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT user_id, role, joined_at FROM group_members WHERE group_id = ?
		ORDER BY CASE role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END, joined_at, rowid`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GroupMember
	for rows.Next() {
		var (
			m      GroupMember
			joined int64
		)
		if err := rows.Scan(&m.UserID, &m.Role, &joined); err != nil {
			return nil, err
		}
		m.JoinedAt = time.Unix(joined, 0)
		out = append(out, m)
	}
	return out, rows.Err()
}

// CreateInvite stores an invite. inv.Code must be unique; callers make it
// random.
func (s *Store) CreateInvite(ctx context.Context, inv Invite, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var open int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM group_invites WHERE group_id = ? AND expires_at > ? AND uses_left > 0`,
		inv.GroupID, now.Unix()).Scan(&open); err != nil {
		return err
	}
	if open >= MaxOpenInvites {
		return ErrTooManyInvites
	}
	// Spent and expired invites are only kept until the next one is made.
	if _, err := tx.ExecContext(ctx, `DELETE FROM group_invites WHERE group_id = ? AND (expires_at <= ? OR uses_left <= 0)`,
		inv.GroupID, now.Unix()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO group_invites (code, group_id, inviter_id, invitee_id, uses_left, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
		inv.Code, inv.GroupID, inv.InviterID, inv.InviteeID, inv.UsesLeft, inv.ExpiresAt.Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// Invite returns an invite by code, or ErrInviteInvalid if there's none.
// It doesn't check expiry.
func (s *Store) Invite(ctx context.Context, code string) (Invite, error) {
	return getInvite(ctx, s.db, code)
}

func getInvite(ctx context.Context, q querier, code string) (Invite, error) {
	var (
		inv     Invite
		expires int64
	)
	err := q.QueryRowContext(ctx, `
		SELECT code, group_id, inviter_id, invitee_id, uses_left, expires_at FROM group_invites WHERE code = ?`, code).
		Scan(&inv.Code, &inv.GroupID, &inv.InviterID, &inv.InviteeID, &inv.UsesLeft, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return Invite{}, ErrInviteInvalid
	}
	inv.ExpiresAt = time.Unix(expires, 0)
	return inv, err
}

// RedeemInvite adds userID to the invite's group and uses up one use.
// Nothing is used up when it fails.
func (s *Store) RedeemInvite(ctx context.Context, code, userID string, now time.Time) (Group, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Group{}, err
	}
	defer tx.Rollback()

	inv, err := getInvite(ctx, tx, code)
	if err != nil {
		return Group{}, err
	}
	if inv.InviteeID != "" && inv.InviteeID != userID {
		return Group{}, ErrInviteNotForYou
	}
	if inv.UsesLeft <= 0 || !now.Before(inv.ExpiresAt) {
		return Group{}, ErrInviteInvalid
	}
	g, err := scanGroup(tx.QueryRowContext(ctx, `SELECT `+groupColumns+` FROM groups g WHERE g.id = ?`, inv.GroupID))
	if errors.Is(err, sql.ErrNoRows) {
		return Group{}, ErrNoGroup
	} else if err != nil {
		return Group{}, err
	}

	var one int
	switch err := tx.QueryRowContext(ctx, `SELECT 1 FROM group_members WHERE group_id = ? AND user_id = ?`, g.ID, userID).Scan(&one); {
	case err == nil:
		return g, ErrAlreadyMember
	case !errors.Is(err, sql.ErrNoRows):
		return Group{}, err
	}
	if g.Members >= MaxMembers {
		return g, ErrGroupFull
	}
	if n, err := groupCount(ctx, tx, userID); err != nil {
		return Group{}, err
	} else if n >= MaxGroupsPerUser {
		return g, ErrTooManyGroups
	}

	if _, err := tx.ExecContext(ctx, `INSERT INTO group_members (group_id, user_id, role, joined_at) VALUES (?, ?, ?, ?)`,
		g.ID, userID, Member, now.Unix()); err != nil {
		return Group{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE group_invites SET uses_left = uses_left - 1 WHERE code = ?`, code); err != nil {
		return Group{}, err
	}
	g.Members++
	return g, tx.Commit()
}

// DeclineInvite deletes an invite meant for userID.
func (s *Store) DeclineInvite(ctx context.Context, code, userID string) (Invite, error) {
	inv, err := s.Invite(ctx, code)
	if err != nil {
		return inv, err
	}
	if inv.InviteeID != userID {
		return inv, ErrInviteNotForYou
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM group_invites WHERE code = ?`, code)
	return inv, err
}

// CanKick says whether someone with role by can remove someone with role
// target: the owner can remove anyone else, and admins can remove members.
func CanKick(by, target Role) bool {
	switch by {
	case Owner:
		return target != Owner
	case Admin:
		return target == Member
	}
	return false
}

func isOwner(r Role) bool   { return r == Owner }
func canManage(r Role) bool { return r == Owner || r == Admin }

// asRole runs fn in a transaction, with by's role, if that role in the group passes allowed,
// checked in that same transaction so it can't change in between. It
// returns ErrNoGroup if the group is gone and ErrNotAllowed if by isn't
// allowed (or isn't a member).
func (s *Store) asRole(ctx context.Context, groupID int64, by string, allowed func(Role) bool, fn func(tx *sql.Tx, role Role) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var r Role
	err = tx.QueryRowContext(ctx, `SELECT role FROM group_members WHERE group_id = ? AND user_id = ?`, groupID, by).Scan(&r)
	if errors.Is(err, sql.ErrNoRows) {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM groups WHERE id = ?)`, groupID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNoGroup
		}
		return ErrNotAllowed
	} else if err != nil {
		return err
	}
	if !allowed(r) {
		return ErrNotAllowed
	}
	if err := fn(tx, r); err != nil {
		return err
	}
	return tx.Commit()
}

// RemoveMember takes a user out of a group, along with their follows in
// it. What they saved to its watchlist stays. by is who's removing them:
// the user themselves to leave, or someone CanKick allows. The owner can't
// be removed; transfer ownership or delete the group instead.
func (s *Store) RemoveMember(ctx context.Context, groupID int64, by, userID string) error {
	anyRole := func(Role) bool { return true }
	return s.asRole(ctx, groupID, by, anyRole, func(tx *sql.Tx, byRole Role) error {
		var r Role
		err := tx.QueryRowContext(ctx, `SELECT role FROM group_members WHERE group_id = ? AND user_id = ?`, groupID, userID).Scan(&r)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotMember
		} else if err != nil {
			return err
		}
		if r == Owner {
			return errors.New("storage: can't remove a group's owner")
		}
		if by != userID && !CanKick(byRole, r) {
			return ErrNotAllowed
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM group_members WHERE group_id = ? AND user_id = ?`, groupID, userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM follows WHERE scope = ? AND user_id = ?`, GroupScope(groupID), userID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE user_prefs SET active_scope = '' WHERE user_id = ? AND active_scope = ?`, userID, GroupScope(groupID))
		return err
	})
}

// SetRole makes a member an admin or a plain member. Only the owner (by)
// can. Ownership changes go through TransferOwnership.
func (s *Store) SetRole(ctx context.Context, groupID int64, by, userID string, role Role) error {
	if role != Admin && role != Member {
		return errors.New("storage: SetRole only sets admin or member")
	}
	return s.asRole(ctx, groupID, by, isOwner, func(tx *sql.Tx, _ Role) error {
		res, err := tx.ExecContext(ctx, `UPDATE group_members SET role = ? WHERE group_id = ? AND user_id = ? AND role != 'owner'`,
			role, groupID, userID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotMember
		}
		return nil
	})
}

// TransferOwnership makes another member the owner; the old owner (by)
// becomes an admin. Only the owner can.
func (s *Store) TransferOwnership(ctx context.Context, groupID int64, by, toUserID string) error {
	return s.asRole(ctx, groupID, by, isOwner, func(tx *sql.Tx, _ Role) error {
		res, err := tx.ExecContext(ctx, `UPDATE group_members SET role = 'owner' WHERE group_id = ? AND user_id = ? AND role != 'owner'`, groupID, toUserID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotMember
		}
		if _, err := tx.ExecContext(ctx, `UPDATE group_members SET role = 'admin' WHERE group_id = ? AND user_id = ?`, groupID, by); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE groups SET owner_id = ? WHERE id = ?`, toUserID, groupID)
		return err
	})
}

// RenameGroup changes a group's name. Only the owner (by) can.
func (s *Store) RenameGroup(ctx context.Context, groupID int64, by, name string) error {
	return s.asRole(ctx, groupID, by, isOwner, func(tx *sql.Tx, _ Role) error {
		_, err := tx.ExecContext(ctx, `UPDATE groups SET name = ? WHERE id = ?`, name, groupID)
		return err
	})
}

// SetInvitePolicy sets who can invite: InvitesAdmins or InvitesAnyone.
// Only admins and the owner (by) can.
func (s *Store) SetInvitePolicy(ctx context.Context, groupID int64, by, policy string) error {
	if policy != InvitesAdmins && policy != InvitesAnyone {
		return errors.New("storage: unknown invite policy")
	}
	return s.asRole(ctx, groupID, by, canManage, func(tx *sql.Tx, _ Role) error {
		_, err := tx.ExecContext(ctx, `UPDATE groups SET invites = ? WHERE id = ?`, policy, groupID)
		return err
	})
}

// GroupStats counts what deleting a group would throw away.
func (s *Store) GroupStats(ctx context.Context, groupID int64) (saved, follows int, err error) {
	scope := GroupScope(groupID)
	err = s.db.QueryRowContext(ctx, `
		SELECT (SELECT COUNT(*) FROM watchlist WHERE scope = ?), (SELECT COUNT(*) FROM follows WHERE scope = ?)`,
		scope, scope).Scan(&saved, &follows)
	return saved, follows, err
}

// DeleteGroup deletes a group with its members, invites, and everything in
// its lists. Only the owner (by) can.
func (s *Store) DeleteGroup(ctx context.Context, groupID int64, by string) error {
	return s.asRole(ctx, groupID, by, isOwner, func(tx *sql.Tx, _ Role) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM groups WHERE id = ?`, groupID); err != nil {
			return err
		}
		// Lists aren't tied to groups by foreign key, since every kind of
		// scope shares them.
		scope := GroupScope(groupID)
		for _, table := range []string{"watchlist", "seen", "follows", "notified", "scope_settings", "notify_prefs"} {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE scope = ?`, scope); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE user_prefs SET active_scope = '' WHERE active_scope = ?`, scope)
		return err
	})
}

// ActiveList returns the scope a user has made their active list, or ""
// for the default (the list where they are).
func (s *Store) ActiveList(ctx context.Context, userID string) (string, error) {
	var scope string
	err := s.db.QueryRowContext(ctx, `SELECT active_scope FROM user_prefs WHERE user_id = ?`, userID).Scan(&scope)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return scope, err
}

// SetActiveList sets a user's active list; "" goes back to the default.
func (s *Store) SetActiveList(ctx context.Context, userID, scope string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO user_prefs (user_id, active_scope) VALUES (?, ?)
		ON CONFLICT (user_id) DO UPDATE SET active_scope = excluded.active_scope`, userID, scope)
	return err
}
