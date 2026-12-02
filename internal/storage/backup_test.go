package storage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestBackupRestores(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	mustSave(t, s, frieren)
	if err := s.AddToWatchlist(ctx, "guild:1", frieren.ID, "u1"); err != nil {
		t.Fatal(err)
	}
	g := mustGroup(t, s, "Family", "owner")
	if err := s.SetNotifyMode(ctx, "owner", GroupScope(g.ID), NotifyDM); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "backup.db")
	if err := s.Backup(ctx, path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Error("the temporary file should be gone")
	}
	if err := s.Backup(ctx, path); err == nil {
		t.Error("a backup must not overwrite another")
	}

	// Restoring is opening the copy: the data and schema version match.
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var want, got int
	s.db.QueryRow("PRAGMA user_version").Scan(&want)
	r.db.QueryRow("PRAGMA user_version").Scan(&got)
	if got != want || got != len(migrations) {
		t.Errorf("user_version %d, want %d", got, want)
	}
	if ok, _ := r.InWatchlist(ctx, "guild:1", frieren.ID); !ok {
		t.Error("watchlist missing from the backup")
	}
	if gs, _ := r.GroupsOf(ctx, "owner"); len(gs) != 1 || gs[0].Name != "Family" {
		t.Errorf("groups: %+v", gs)
	}
	if p, _ := r.NotifyPref(ctx, "owner", GroupScope(g.ID)); p.Mode != NotifyDM {
		t.Errorf("notify prefs: %+v", p)
	}

	if n, err := s.Size(ctx); err != nil || n <= 0 {
		t.Errorf("size %d, %v", n, err)
	}
}

func TestBackupClearsLeftoverTemp(t *testing.T) {
	s := newStore(t)
	path := filepath.Join(t.TempDir(), "backup.db")
	if err := os.WriteFile(path+".tmp", []byte("half-written"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Backup(context.Background(), path); err != nil {
		t.Fatal(err)
	}
}

func TestBackupCheckRejectsGarbage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.db")
	os.WriteFile(path, []byte("not a database at all, just some bytes padding it out to look real"), 0o600)
	if err := checkBackup(context.Background(), path); err == nil {
		t.Error("garbage passed the check")
	}
}
