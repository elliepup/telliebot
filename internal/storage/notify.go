package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// How a person hears about new episodes on a list.
const (
	NotifyDefault = ""        // the list's default: channel for servers, DM for groups
	NotifyDM      = "dm"      // a DM with the episode card
	NotifyChannel = "channel" // a mention in the list's notification channel
	NotifyBoth    = "both"
)

// ValidNotifyMode reports whether mode can be chosen.
func ValidNotifyMode(mode string) bool {
	return mode == NotifyDM || mode == NotifyChannel || mode == NotifyBoth
}

// dm_failed values.
const (
	dmWorking = 0
	dmFailed  = 1
	dmTold    = 2 // failed, and they've been told
)

// NotifyPref is one person's delivery setting for one list.
type NotifyPref struct {
	Scope string
	Mode  string
	// DMFailed is set when a DM to them couldn't be delivered, until they
	// choose a setting again.
	DMFailed bool
}

// NotifyPrefs returns the settings people have for a scope, by user. People
// with no row use the default.
func (s *Store) NotifyPrefs(ctx context.Context, scope string) (map[string]NotifyPref, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user_id, mode, dm_failed FROM notify_prefs WHERE scope = ?`, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]NotifyPref{}
	for rows.Next() {
		var u string
		var failed int
		p := NotifyPref{Scope: scope}
		if err := rows.Scan(&u, &p.Mode, &failed); err != nil {
			return nil, err
		}
		p.DMFailed = failed != dmWorking
		out[u] = p
	}
	return out, rows.Err()
}

// NotifyPrefsOf returns every setting a user has, by scope.
func (s *Store) NotifyPrefsOf(ctx context.Context, userID string) (map[string]NotifyPref, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT scope, mode, dm_failed FROM notify_prefs WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]NotifyPref{}
	for rows.Next() {
		var p NotifyPref
		var failed int
		if err := rows.Scan(&p.Scope, &p.Mode, &failed); err != nil {
			return nil, err
		}
		p.DMFailed = failed != dmWorking
		out[p.Scope] = p
	}
	return out, rows.Err()
}

// SetNotifyMode sets how a user hears about new episodes on a list, and
// clears any recorded DM failure.
func (s *Store) SetNotifyMode(ctx context.Context, userID, scope, mode string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO notify_prefs (user_id, scope, mode, dm_failed) VALUES (?, ?, ?, 0)
		ON CONFLICT (user_id, scope) DO UPDATE SET mode = excluded.mode, dm_failed = 0`,
		userID, scope, mode)
	return err
}

// MarkDMFailed records that a DM to a user about a list couldn't be
// delivered. A failure they've already been told about stays told.
func (s *Store) MarkDMFailed(ctx context.Context, userID, scope string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO notify_prefs (user_id, scope, dm_failed) VALUES (?, ?, ?)
		ON CONFLICT (user_id, scope) DO UPDATE SET dm_failed = MAX(dm_failed, excluded.dm_failed)`,
		userID, scope, dmFailed)
	return err
}

// TakeDMFailures returns the scopes whose DMs to a user failed and that
// they haven't been told about, and marks them told.
func (s *Store) TakeDMFailures(ctx context.Context, userID string) ([]string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT scope FROM notify_prefs WHERE user_id = ? AND dm_failed = ? ORDER BY scope`, userID, dmFailed)
	if err != nil {
		return nil, err
	}
	var scopes []string
	for rows.Next() {
		var sc string
		if err := rows.Scan(&sc); err != nil {
			rows.Close()
			return nil, err
		}
		scopes = append(scopes, sc)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(scopes) == 0 {
		return nil, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE notify_prefs SET dm_failed = ? WHERE user_id = ? AND dm_failed = ?`, dmTold, userID, dmFailed); err != nil {
		return nil, err
	}
	return scopes, tx.Commit()
}

// NotifyPref returns a user's setting for one scope (the default if unset).
func (s *Store) NotifyPref(ctx context.Context, userID, scope string) (NotifyPref, error) {
	p := NotifyPref{Scope: scope}
	var failed int
	err := s.db.QueryRowContext(ctx, `SELECT mode, dm_failed FROM notify_prefs WHERE user_id = ? AND scope = ?`, userID, scope).
		Scan(&p.Mode, &failed)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	p.DMFailed = failed != dmWorking
	return p, err
}

// IsGuildScope reports whether a scope is a server's list.
func IsGuildScope(scope string) bool { return strings.HasPrefix(scope, "guild:") }
