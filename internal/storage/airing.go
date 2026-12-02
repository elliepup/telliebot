package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/elliepup/telliebot/internal/pick"
)

// Follow subscribes a user to new-episode notifications for a title in a
// scope. It reports whether they weren't already following it.
func (s *Store) Follow(ctx context.Context, scope, key, userID string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO follows (scope, key, user_id, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT DO NOTHING`,
		scope, key, userID, s.now().Unix())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// Unfollow removes a user's follow. It reports whether there was one.
func (s *Store) Unfollow(ctx context.Context, scope, key, userID string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM follows WHERE scope = ? AND key = ? AND user_id = ?`, scope, key, userID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// IsFollowing reports whether a user follows a title in a scope.
func (s *Store) IsFollowing(ctx context.Context, scope, key, userID string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM follows WHERE scope = ? AND key = ? AND user_id = ?`, scope, key, userID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// Followers returns who follows a title in a scope, earliest first.
func (s *Store) Followers(ctx context.Context, scope, key string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT user_id FROM follows WHERE scope = ? AND key = ? ORDER BY created_at, rowid`, scope, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// Followed returns the titles followed in a scope, by anyone when userID is
// empty or else by that user, in title order.
func (s *Store) Followed(ctx context.Context, scope, userID string) ([]pick.Result, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT i.data FROM items i
		WHERE i.key IN (SELECT key FROM follows WHERE scope = ? AND (? = '' OR user_id = ?))
		ORDER BY i.title COLLATE NOCASE`,
		scope, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pick.Result
	for rows.Next() {
		r, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// FollowersByScope returns everyone following a title, by scope.
func (s *Store) FollowersByScope(ctx context.Context, key string) (map[string][]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT scope, user_id FROM follows WHERE key = ? ORDER BY scope, created_at, rowid`, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var sc, u string
		if err := rows.Scan(&sc, &u); err != nil {
			return nil, err
		}
		out[sc] = append(out[sc], u)
	}
	return out, rows.Err()
}

// DropFollows removes every follow of a title, in every scope, along with
// its episodes. It returns the scopes that were following it.
func (s *Store) DropFollows(ctx context.Context, key string) ([]string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT scope FROM follows WHERE key = ? ORDER BY scope`, key)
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

	for _, q := range []string{
		`DELETE FROM follows WHERE key = ?`,
		`DELETE FROM episodes WHERE key = ?`,
		`DELETE FROM tracked WHERE key = ?`,
	} {
		if _, err := tx.ExecContext(ctx, q, key); err != nil {
			return nil, err
		}
	}
	return scopes, tx.Commit()
}

// StaleFollowed returns up to limit followed titles that haven't been
// checked for episodes since before, never-checked ones first.
func (s *Store) StaleFollowed(ctx context.Context, before time.Time, limit int) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT f.key FROM (SELECT DISTINCT key FROM follows) f
		LEFT JOIN tracked t ON t.key = f.key
		WHERE t.checked_at IS NULL OR t.checked_at < ?
		ORDER BY COALESCE(t.checked_at, 0), f.key
		LIMIT ?`,
		before.Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// Tracking returns when a title was last checked for episodes (the zero
// time if never) and whether it had ended then.
func (s *Store) Tracking(ctx context.Context, key string) (checkedAt time.Time, ended bool, err error) {
	var at int64
	err = s.db.QueryRowContext(ctx, `SELECT checked_at, ended FROM tracked WHERE key = ?`, key).Scan(&at, &ended)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return time.Unix(at, 0), ended, nil
}

// TouchTracked records a failed check of a title's schedule at now, so it
// waits its turn like the others instead of being retried every tick. What
// was known about it before is kept.
func (s *Store) TouchTracked(ctx context.Context, key string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO tracked (key, ended, checked_at) VALUES (?, 0, ?)
		ON CONFLICT (key) DO UPDATE SET checked_at = excluded.checked_at`,
		key, now.Unix())
	return err
}

// LastEpisode returns when a title's latest known episode airs, or the zero
// time if none is known.
func (s *Store) LastEpisode(ctx context.Context, key string) (time.Time, error) {
	var at sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(airs_at) FROM episodes WHERE key = ?`, key).Scan(&at); err != nil {
		return time.Time{}, err
	}
	if !at.Valid {
		return time.Time{}, nil
	}
	return time.Unix(at.Int64, 0).UTC(), nil
}

// SaveAiring records a look at a title's schedule taken at now. Episodes
// after now are replaced by a.Upcoming, since dates move; ones that have
// already aired are kept until they've been announced, and dropped after
// keepAired. now comes from the caller so it matches the clock that decides
// what's due.
func (s *Store) SaveAiring(ctx context.Context, key string, a pick.Airing, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO tracked (key, ended, checked_at) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET ended = excluded.ended, checked_at = excluded.checked_at`,
		key, a.Ended, now.Unix()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM episodes WHERE key = ? AND (airs_at > ? OR airs_at < ?)`,
		key, now.Unix(), now.Add(-keepAired).Unix()); err != nil {
		return err
	}
	for _, e := range a.Upcoming {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO episodes (key, season, number, name, airs_at, date_only) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (key, season, number) DO UPDATE SET
				name = excluded.name, airs_at = excluded.airs_at, date_only = excluded.date_only`,
			key, e.Season, e.Number, e.Name, e.AirsAt.Unix(), e.DateOnly); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// keepAired is how long aired episodes stay around, which bounds how late a
// notification can still go out after downtime.
const keepAired = 7 * 24 * time.Hour

// Scheduled is an episode of a followed title, in a scope that follows it.
type Scheduled struct {
	Scope   string
	Item    pick.Result
	Episode pick.Episode
	// Since is when the scope first followed the title. Only set by
	// Unannounced, so episodes from before then aren't announced.
	Since time.Time
}

// Schedule returns the episodes of titles followed in a scope that air in
// [from, to), soonest first.
func (s *Store) Schedule(ctx context.Context, scope string, from, to time.Time) ([]Scheduled, error) {
	return s.scheduled(ctx, `
		SELECT ?, i.data, e.season, e.number, e.name, e.airs_at, e.date_only, 0
		FROM episodes e JOIN items i ON i.key = e.key
		WHERE e.key IN (SELECT key FROM follows WHERE scope = ?)
			AND e.airs_at >= ? AND e.airs_at < ?
		ORDER BY e.airs_at, i.title COLLATE NOCASE, e.season, e.number`,
		scope, scope, from.Unix(), to.Unix())
}

// Unannounced returns, for every scope, the episodes of titles it follows
// that air in [from, to) and haven't been announced there yet.
func (s *Store) Unannounced(ctx context.Context, from, to time.Time) ([]Scheduled, error) {
	return s.scheduled(ctx, `
		SELECT f.scope, i.data, e.season, e.number, e.name, e.airs_at, e.date_only, f.since
		FROM episodes e
		JOIN (SELECT scope, key, MIN(created_at) AS since FROM follows GROUP BY scope, key) f ON f.key = e.key
		JOIN items i ON i.key = e.key
		WHERE e.airs_at >= ? AND e.airs_at < ?
			AND NOT EXISTS (SELECT 1 FROM notified n WHERE n.scope = f.scope
				AND n.key = e.key AND n.season = e.season AND n.number = e.number)
		ORDER BY e.airs_at, f.scope, e.key, e.season, e.number`,
		from.Unix(), to.Unix())
}

func (s *Store) scheduled(ctx context.Context, q string, args ...any) ([]Scheduled, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Scheduled
	for rows.Next() {
		var (
			sc       Scheduled
			data     string
			airsAt   int64
			dateOnly bool
			since    int64
		)
		if err := rows.Scan(&sc.Scope, &data, &sc.Episode.Season, &sc.Episode.Number, &sc.Episode.Name, &airsAt, &dateOnly, &since); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(data), &sc.Item); err != nil {
			return nil, err
		}
		sc.Episode.AirsAt = time.Unix(airsAt, 0).UTC()
		if since > 0 {
			sc.Since = time.Unix(since, 0).UTC()
		}
		sc.Episode.DateOnly = dateOnly
		out = append(out, sc)
	}
	return out, rows.Err()
}

// MarkAnnounced records that an episode was announced in a scope. It
// reports false if it already had been, so a caller can claim an episode
// before sending and never send it twice.
func (s *Store) MarkAnnounced(ctx context.Context, scope, key string, e pick.Episode) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO notified (scope, key, season, number, sent_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT DO NOTHING`,
		scope, key, e.Season, e.Number, s.now().Unix())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// PruneAnnounced forgets announcements older than keepAired, by which time
// their episodes are gone too.
func (s *Store) PruneAnnounced(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM notified WHERE sent_at < ?`, s.now().Add(-2*keepAired).Unix())
	return err
}

// Settings are a scope's notification preferences.
type Settings struct {
	// ChannelID is where a server's notifications are posted. Unused in DMs.
	ChannelID string
	// Timezone is an IANA name, like "America/New_York". Empty means UTC.
	Timezone string
	// ChannelError says why posting in the channel last failed, when it
	// did: one of the Channel* reasons. Empty while posting works.
	ChannelError   string
	ChannelErrorAt time.Time
	// ChannelGuild is the server a group's channel is in. Empty for a
	// server's own settings, whose channel is in that server.
	ChannelGuild string
}

// Why posting in a notification channel failed.
const (
	ChannelDeleted     = "deleted"     // the channel is gone
	ChannelNoAccess    = "access"      // the bot can't see the channel
	ChannelPermissions = "permissions" // the bot can't post or embed there
)

// Channel returns the channel to post in, or "" if none is set or posting
// there is failing.
func (st Settings) Channel() string {
	if st.ChannelError != "" {
		return ""
	}
	return st.ChannelID
}

// Settings returns a scope's settings, which are empty if never set.
func (s *Store) Settings(ctx context.Context, scope string) (Settings, error) {
	var st Settings
	var at int64
	err := s.db.QueryRowContext(ctx, `
		SELECT channel_id, timezone, channel_error, channel_error_at, channel_guild
		FROM scope_settings WHERE scope = ?`, scope).
		Scan(&st.ChannelID, &st.Timezone, &st.ChannelError, &at, &st.ChannelGuild)
	if errors.Is(err, sql.ErrNoRows) {
		return Settings{}, nil
	}
	if at != 0 {
		st.ChannelErrorAt = time.Unix(at, 0)
	}
	return st, err
}

// SetChannel sets where a server's notifications go, and forgets any
// failure to post in the old one.
func (s *Store) SetChannel(ctx context.Context, scope, channelID string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO scope_settings (scope, channel_id) VALUES (?, ?)
		ON CONFLICT (scope) DO UPDATE SET channel_id = excluded.channel_id,
			channel_error = '', channel_error_at = 0, channel_warned = 0`,
		scope, channelID)
	return err
}

// SetGroupChannel sets a group's channel and the server it's in, or clears
// it when channelID is empty. Any failure to post in the old one is
// forgotten.
func (s *Store) SetGroupChannel(ctx context.Context, scope, guildID, channelID string) error {
	if channelID == "" {
		guildID = ""
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO scope_settings (scope, channel_id, channel_guild) VALUES (?, ?, ?)
		ON CONFLICT (scope) DO UPDATE SET channel_id = excluded.channel_id, channel_guild = excluded.channel_guild,
			channel_error = '', channel_error_at = 0, channel_warned = 0`,
		scope, channelID, guildID)
	return err
}

// MarkChannelFailed records that posting in a scope's channel failed for
// good. It does nothing if the channel has changed since.
func (s *Store) MarkChannelFailed(ctx context.Context, scope, channelID, reason string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE scope_settings SET channel_error = ?, channel_error_at = ?
		WHERE scope = ? AND channel_id = ?`,
		reason, at.Unix(), scope, channelID)
	return err
}

// ClearChannelFailure records that posting in a scope's channel works
// again, so the server can be warned afresh if it breaks later.
func (s *Store) ClearChannelFailure(ctx context.Context, scope string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE scope_settings SET channel_error = '', channel_error_at = 0, channel_warned = 0
		WHERE scope = ? AND (channel_error != '' OR channel_warned != 0)`, scope)
	return err
}

// TakeChannelWarning reports whether a scope's channel is failing and the
// server hasn't been warned yet, and marks it warned.
func (s *Store) TakeChannelWarning(ctx context.Context, scope string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE scope_settings SET channel_warned = 1
		WHERE scope = ? AND channel_error != '' AND channel_warned = 0`, scope)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SetChannelIfUnset sets the channel only if none is set yet. It reports
// whether it did.
func (s *Store) SetChannelIfUnset(ctx context.Context, scope, channelID string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO scope_settings (scope, channel_id) VALUES (?, ?)
		ON CONFLICT (scope) DO UPDATE SET channel_id = excluded.channel_id
		WHERE scope_settings.channel_id = ''`,
		scope, channelID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// SetTimezone sets a scope's time zone (an IANA name; empty for UTC).
func (s *Store) SetTimezone(ctx context.Context, scope, tz string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO scope_settings (scope, timezone) VALUES (?, ?)
		ON CONFLICT (scope) DO UPDATE SET timezone = excluded.timezone`,
		scope, tz)
	return err
}

type scanner interface{ Scan(dest ...any) error }

func scanItem(row scanner) (pick.Result, error) {
	var data string
	if err := row.Scan(&data); err != nil {
		return pick.Result{}, err
	}
	var r pick.Result
	err := json.Unmarshal([]byte(data), &r)
	return r, err
}
