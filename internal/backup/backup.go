// Package backup makes daily copies of the database into a folder and
// keeps the newest few.
package backup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	prefix = "telliebot-"
	suffix = ".db"
	// checkEvery is how often the runner looks whether a backup is due.
	checkEvery = 10 * time.Minute
	// staleAfter is when a missing backup is worth a warning.
	staleAfter = 48 * time.Hour
	// headroom is how much more free space than the database's size a
	// backup needs, so it can never fill the disk.
	headroom = 2
)

// Store is what's backed up.
type Store interface {
	Backup(ctx context.Context, path string) error
	Size(ctx context.Context) (int64, error)
}

// Runner makes one backup a day, after Hour (UTC), into Dir, and keeps
// the newest Keep.
type Runner struct {
	Store Store
	Dir   string
	Hour  int
	Keep  int
	Now   func() time.Time
	// FreeSpace returns the bytes free on the disk holding a folder. It's
	// replaced in tests.
	FreeSpace func(dir string) (uint64, error)
	// lastWarned avoids repeating the stale warning every check.
	lastWarned time.Time
}

// New returns a Runner with the real clock and disk.
func New(store Store, dir string, hour, keep int) *Runner {
	return &Runner{Store: store, Dir: dir, Hour: hour, Keep: keep, Now: time.Now, FreeSpace: freeSpace}
}

// CheckDir makes sure dir exists and can be written, so a bad setting is
// caught at startup instead of at the first backup.
func CheckDir(dir string) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".write-check-*")
	if err != nil {
		return fmt.Errorf("can't write to %s: %w", dir, err)
	}
	name := f.Name()
	f.Close()
	return os.Remove(name)
}

// Run checks for a due backup now and then every few minutes, until ctx is
// done.
func (r *Runner) Run(ctx context.Context) {
	t := time.NewTicker(checkEvery)
	defer t.Stop()
	for {
		r.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick makes today's backup if it's due and not made yet.
func (r *Runner) Tick(ctx context.Context) {
	now := r.Now().UTC()
	if now.Hour() < r.Hour {
		return
	}
	path := filepath.Join(r.Dir, prefix+now.Format(time.DateOnly)+suffix)
	if _, err := os.Stat(path); err == nil {
		return // already done today
	}
	if err := r.backup(ctx, path); err != nil {
		slog.Error("backup failed", "path", path, "err", err)
		r.warnIfStale(now)
		return
	}
	r.prune()
}

func (r *Runner) backup(ctx context.Context, path string) error {
	start := r.Now()
	size, err := r.Store.Size(ctx)
	if err != nil {
		return fmt.Errorf("database size: %w", err)
	}
	if r.FreeSpace != nil {
		free, err := r.FreeSpace(r.Dir)
		if err != nil {
			slog.Warn("check free space; backing up anyway", "dir", r.Dir, "err", err)
		} else if need := uint64(size) * headroom; free < need {
			return fmt.Errorf("only %d bytes free in %s, need %d", free, r.Dir, need)
		}
	}
	if err := r.Store.Backup(ctx, path); err != nil {
		return err
	}
	var written int64
	if fi, err := os.Stat(path); err == nil {
		written = fi.Size()
	}
	slog.Info("backed up the database", "path", path, "bytes", written, "took", r.Now().Sub(start).Round(time.Millisecond))
	return nil
}

// backups lists the backups in Dir, oldest first.
func (r *Runner) backups() ([]string, error) {
	entries, err := os.ReadDir(r.Dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		date, ok := strings.CutPrefix(name, prefix)
		if !ok || e.IsDir() {
			continue
		}
		date, ok = strings.CutSuffix(date, suffix)
		if !ok {
			continue
		}
		if _, err := time.Parse(time.DateOnly, date); err != nil {
			continue
		}
		out = append(out, name)
	}
	sort.Strings(out) // dates sort as text
	return out, nil
}

// prune deletes all but the newest Keep backups. It only runs after a
// backup has succeeded, so there's always at least one.
func (r *Runner) prune() {
	names, err := r.backups()
	if err != nil {
		slog.Warn("list backups", "err", err)
		return
	}
	for len(names) > r.Keep {
		path := filepath.Join(r.Dir, names[0])
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("delete old backup", "path", path, "err", err)
		} else {
			slog.Info("deleted old backup", "path", path)
		}
		names = names[1:]
	}
}

// warnIfStale warns, at most once a day, when the newest good backup is
// older than staleAfter.
func (r *Runner) warnIfStale(now time.Time) {
	names, err := r.backups()
	if err != nil {
		return
	}
	last := "never"
	if len(names) > 0 {
		newest := names[len(names)-1]
		day, _ := time.Parse(time.DateOnly, strings.TrimSuffix(strings.TrimPrefix(newest, prefix), suffix))
		if now.Sub(day) < staleAfter {
			return
		}
		last = day.Format(time.DateOnly)
	}
	if now.Sub(r.lastWarned) < 24*time.Hour {
		return
	}
	r.lastWarned = now
	slog.Warn("no recent database backup", "dir", r.Dir, "last", last)
}
