package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeStore writes a small file as its backup.
type fakeStore struct {
	size  int64
	err   error
	calls int
}

func (f *fakeStore) Backup(_ context.Context, path string) error {
	f.calls++
	if f.err != nil {
		return f.err
	}
	return os.WriteFile(path, []byte("backup"), 0o600)
}

func (f *fakeStore) Size(context.Context) (int64, error) { return f.size, nil }

var day0 = time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)

func newRunner(t *testing.T, st Store) (*Runner, *time.Time) {
	t.Helper()
	now := day0
	r := &Runner{
		Store: st, Dir: t.TempDir(), Hour: 3, Keep: 3,
		Now:       func() time.Time { return now },
		FreeSpace: func(string) (uint64, error) { return 1 << 30, nil },
	}
	return r, &now
}

func files(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

func TestBacksUpOnceADayAfterTheHour(t *testing.T) {
	st := &fakeStore{size: 100}
	r, now := newRunner(t, st)

	*now = day0.Add(2 * time.Hour) // before 03:00
	r.Tick(ctx)
	if st.calls != 0 {
		t.Fatal("too early")
	}
	*now = day0.Add(3 * time.Hour)
	r.Tick(ctx)
	*now = day0.Add(5 * time.Hour) // later the same day, or after a restart
	r.Tick(ctx)
	if st.calls != 1 {
		t.Errorf("want one backup today, got %d", st.calls)
	}
	if got := files(t, r.Dir); !slices.Equal(got, []string{"telliebot-2027-03-01.db"}) {
		t.Errorf("files: %v", got)
	}
}

func TestKeepsTheNewest(t *testing.T) {
	st := &fakeStore{size: 100}
	r, now := newRunner(t, st)
	// Files that aren't backups are left alone.
	os.WriteFile(filepath.Join(r.Dir, "notes.txt"), nil, 0o600)
	os.WriteFile(filepath.Join(r.Dir, "telliebot-latest.db"), nil, 0o600)

	for d := range 5 {
		*now = day0.AddDate(0, 0, d).Add(4 * time.Hour)
		r.Tick(ctx)
	}
	want := []string{"notes.txt", "telliebot-2027-03-03.db", "telliebot-2027-03-04.db", "telliebot-2027-03-05.db", "telliebot-latest.db"}
	if got := files(t, r.Dir); !slices.Equal(got, want) {
		t.Errorf("files: %v", got)
	}
}

func TestFailureKeepsOldBackups(t *testing.T) {
	st := &fakeStore{size: 100}
	r, now := newRunner(t, st)
	for d := range 3 {
		*now = day0.AddDate(0, 0, d).Add(4 * time.Hour)
		r.Tick(ctx)
	}
	st.err = errors.New("disk on fire")
	for d := 3; d < 6; d++ {
		*now = day0.AddDate(0, 0, d).Add(4 * time.Hour)
		r.Tick(ctx)
	}
	if got := files(t, r.Dir); len(got) != 3 || got[0] != "telliebot-2027-03-01.db" {
		t.Errorf("old backups must survive failures: %v", got)
	}
	// The newest backup is from Mar 3: not stale on Mar 4, then warned on
	// Mar 5 and again a day later.
	if want := day0.AddDate(0, 0, 5).Add(4 * time.Hour); !r.lastWarned.Equal(want) {
		t.Errorf("last warned %v, want %v", r.lastWarned, want)
	}
}

func TestStaleWarningNotRepeatedWithinADay(t *testing.T) {
	st := &fakeStore{size: 100, err: errors.New("nope")}
	r, now := newRunner(t, st)
	*now = day0.Add(4 * time.Hour)
	r.Tick(ctx)
	first := r.lastWarned
	if first.IsZero() {
		t.Fatal("no backups ever: should warn")
	}
	*now = day0.Add(5 * time.Hour)
	r.Tick(ctx)
	if !r.lastWarned.Equal(first) {
		t.Error("warned twice in a day")
	}
}

func TestSkipsWhenTheDiskIsNearlyFull(t *testing.T) {
	st := &fakeStore{size: 1000}
	r, now := newRunner(t, st)
	r.FreeSpace = func(string) (uint64, error) { return 1500, nil } // less than twice the size
	*now = day0.Add(4 * time.Hour)
	r.Tick(ctx)
	if st.calls != 0 || len(files(t, r.Dir)) != 0 {
		t.Error("shouldn't back up without room")
	}
	r.FreeSpace = func(string) (uint64, error) { return 0, errors.New("statfs failed") }
	r.Tick(ctx)
	if st.calls != 1 {
		t.Error("an unknown free space shouldn't stop backups")
	}
}

func TestCheckDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "backups")
	if err := CheckDir(dir); err != nil {
		t.Fatal(err)
	}
	if got := files(t, dir); len(got) != 0 {
		t.Errorf("the write check should clean up: %v", got)
	}
	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	ro := t.TempDir()
	os.Chmod(ro, 0o500)
	defer os.Chmod(ro, 0o700)
	if err := CheckDir(ro); err == nil || !strings.Contains(err.Error(), "can't write") {
		t.Errorf("read-only: %v", err)
	}
}

var ctx = context.Background()
