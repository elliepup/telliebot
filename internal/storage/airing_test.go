package storage

import (
	"testing"
	"time"

	"github.com/elliepup/telliebot/internal/pick"
)

var severance = pick.Result{ID: "tmdb:tv:95396", Kind: pick.Show, Title: "Severance", Ongoing: true}

func at(h int) time.Time { return time.Date(2027, 1, 10, h, 0, 0, 0, time.UTC) }

func TestFollowUnfollow(t *testing.T) {
	s := newStore(t)
	mustSave(t, s, frieren)

	if added, err := s.Follow(ctx, scope, frieren.ID, "u1"); err != nil || !added {
		t.Fatalf("first follow: added=%v err=%v", added, err)
	}
	if added, _ := s.Follow(ctx, scope, frieren.ID, "u1"); added {
		t.Error("following twice should report not added")
	}
	s.Follow(ctx, scope, frieren.ID, "u2")
	s.Follow(ctx, other, frieren.ID, "u3")

	got, err := s.Followers(ctx, scope, frieren.ID)
	if err != nil || len(got) != 2 || got[0] != "u1" || got[1] != "u2" {
		t.Errorf("followers: got %v, %v", got, err)
	}
	if ok, _ := s.IsFollowing(ctx, other, frieren.ID, "u1"); ok {
		t.Error("follows are per scope")
	}

	if removed, _ := s.Unfollow(ctx, scope, frieren.ID, "u1"); !removed {
		t.Error("unfollow should report removed")
	}
	if removed, _ := s.Unfollow(ctx, scope, frieren.ID, "u1"); removed {
		t.Error("second unfollow should report nothing removed")
	}
	if ok, _ := s.IsFollowing(ctx, scope, frieren.ID, "u2"); !ok {
		t.Error("other followers are unaffected")
	}
}

func TestFollowed(t *testing.T) {
	s := newStore(t)
	mustSave(t, s, frieren, severance)
	s.Follow(ctx, scope, severance.ID, "u1")
	s.Follow(ctx, scope, frieren.ID, "u2")
	s.Follow(ctx, scope, frieren.ID, "u1")

	all, err := s.Followed(ctx, scope, "")
	if err != nil || len(all) != 2 || all[0].Title != "Frieren" || all[1].Title != "Severance" {
		t.Errorf("all followed: got %v, %v", all, err)
	}
	mine, _ := s.Followed(ctx, scope, "u2")
	if len(mine) != 1 || mine[0].ID != frieren.ID {
		t.Errorf("u2's follows: got %v", mine)
	}
	if none, _ := s.Followed(ctx, other, ""); len(none) != 0 {
		t.Errorf("other scope: got %v", none)
	}
}

func TestStaleFollowedAndSaveAiring(t *testing.T) {
	s := newStore(t)
	mustSave(t, s, frieren, severance)
	s.Follow(ctx, scope, frieren.ID, "u1")
	s.Follow(ctx, other, frieren.ID, "u2")
	s.Follow(ctx, scope, severance.ID, "u1")

	s.now = func() time.Time { return at(12) }
	keys, err := s.StaleFollowed(ctx, at(12), 10)
	if err != nil || len(keys) != 2 {
		t.Fatalf("never-checked titles are stale (once each): got %v, %v", keys, err)
	}

	if err := s.SaveAiring(ctx, frieren.ID, pick.Airing{}, s.now()); err != nil {
		t.Fatal(err)
	}
	keys, _ = s.StaleFollowed(ctx, at(6), 10)
	if len(keys) != 1 || keys[0] != severance.ID {
		t.Errorf("just-checked title shouldn't be stale: got %v", keys)
	}
	if got, ended, _ := s.Tracking(ctx, frieren.ID); !got.Equal(at(12)) || ended {
		t.Errorf("tracking: got %v, ended=%v", got, ended)
	}
	if got, _, _ := s.Tracking(ctx, severance.ID); !got.IsZero() {
		t.Errorf("never checked: got %v", got)
	}
	s.SaveAiring(ctx, severance.ID, pick.Airing{Ended: true}, s.now())
	if _, ended, _ := s.Tracking(ctx, severance.ID); !ended {
		t.Error("ended should be recorded")
	}
}

func TestSaveAiringReplacesFutureKeepsAired(t *testing.T) {
	s := newStore(t)
	mustSave(t, s, frieren)
	s.Follow(ctx, scope, frieren.ID, "u1")

	s.now = func() time.Time { return at(0) }
	s.SaveAiring(ctx, frieren.ID, pick.Airing{Upcoming: []pick.Episode{
		{Number: 7, AirsAt: at(10)},
		{Number: 8, AirsAt: at(10).Add(7 * 24 * time.Hour)},
	}}, s.now())

	// Episode 7 has aired; episode 8 got pushed back a week.
	s.now = func() time.Time { return at(12) }
	s.SaveAiring(ctx, frieren.ID, pick.Airing{Upcoming: []pick.Episode{
		{Number: 8, AirsAt: at(10).Add(14 * 24 * time.Hour)},
	}}, s.now())

	if last, _ := s.LastEpisode(ctx, frieren.ID); !last.Equal(at(10).Add(14 * 24 * time.Hour)) {
		t.Errorf("last episode: got %v", last)
	}
	if last, _ := s.LastEpisode(ctx, "anilist:999"); !last.IsZero() {
		t.Errorf("no episodes: got %v", last)
	}

	got, err := s.Schedule(ctx, scope, at(0), at(0).Add(30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Episode.Number != 7 || got[1].Episode.Number != 8 {
		t.Fatalf("got %+v", got)
	}
	if want := at(10).Add(14 * 24 * time.Hour); !got[1].Episode.AirsAt.Equal(want) {
		t.Errorf("episode 8 should move to %v, got %v", want, got[1].Episode.AirsAt)
	}
	if got[0].Item.Title != "Frieren" || got[0].Scope != scope {
		t.Errorf("row: got %+v", got[0])
	}
	if s2, _ := s.Schedule(ctx, other, at(0), at(0).Add(30*24*time.Hour)); len(s2) != 0 {
		t.Errorf("other scope follows nothing: got %v", s2)
	}

	// Much later, the aired episode is cleaned up.
	s.now = func() time.Time { return at(12).Add(8 * 24 * time.Hour) }
	s.SaveAiring(ctx, frieren.ID, pick.Airing{}, s.now())
	if got, _ := s.Schedule(ctx, scope, at(0), at(0).Add(30*24*time.Hour)); len(got) != 0 {
		t.Errorf("old aired episode should be dropped, and future ones replaced: got %+v", got)
	}
}

func TestUnannouncedAndMarkAnnounced(t *testing.T) {
	s := newStore(t)
	mustSave(t, s, frieren, severance)
	s.Follow(ctx, scope, frieren.ID, "u1")
	s.Follow(ctx, scope, frieren.ID, "u2") // two followers, one announcement
	s.Follow(ctx, other, frieren.ID, "u3")
	s.Follow(ctx, scope, severance.ID, "u1")

	s.now = func() time.Time { return at(0) }
	ep7 := pick.Episode{Number: 7, AirsAt: at(10)}
	s.SaveAiring(ctx, frieren.ID, pick.Airing{Upcoming: []pick.Episode{ep7}}, s.now())
	s.SaveAiring(ctx, severance.ID, pick.Airing{Upcoming: []pick.Episode{
		{Season: 3, Number: 1, Name: "Hello", AirsAt: at(0).Add(48 * time.Hour), DateOnly: true},
	}}, s.now())

	got, err := s.Unannounced(ctx, at(0), at(0).Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Scope != scope || got[1].Scope != other {
		t.Fatalf("want Frieren once per scope, got %+v", got)
	}

	if first, _ := s.MarkAnnounced(ctx, scope, frieren.ID, ep7); !first {
		t.Error("first announcement should be claimed")
	}
	if again, _ := s.MarkAnnounced(ctx, scope, frieren.ID, ep7); again {
		t.Error("an episode can only be claimed once per scope")
	}
	got, _ = s.Unannounced(ctx, at(0), at(0).Add(24*time.Hour))
	if len(got) != 1 || got[0].Scope != other {
		t.Errorf("after announcing in scope: got %+v", got)
	}

	later, _ := s.Unannounced(ctx, at(0), at(0).Add(72*time.Hour))
	var sev *Scheduled
	for k := range later {
		if later[k].Item.ID == severance.ID {
			sev = &later[k]
		}
	}
	if sev == nil || !sev.Episode.DateOnly || sev.Episode.Season != 3 || sev.Episode.Name != "Hello" {
		t.Errorf("date-only episode: got %+v", sev)
	}
}

func TestDropFollows(t *testing.T) {
	s := newStore(t)
	mustSave(t, s, frieren)
	s.Follow(ctx, scope, frieren.ID, "u1")
	s.Follow(ctx, other, frieren.ID, "u2")
	s.now = func() time.Time { return at(0) }
	s.SaveAiring(ctx, frieren.ID, pick.Airing{Upcoming: []pick.Episode{{Number: 1, AirsAt: at(10)}}}, s.now())

	scopes, err := s.DropFollows(ctx, frieren.ID)
	if err != nil || len(scopes) != 2 {
		t.Fatalf("got %v, %v", scopes, err)
	}
	if f, _ := s.Followed(ctx, scope, ""); len(f) != 0 {
		t.Errorf("follows remain: %v", f)
	}
	if u, _ := s.Unannounced(ctx, at(0), at(23)); len(u) != 0 {
		t.Errorf("episodes remain: %v", u)
	}
	if c, _, _ := s.Tracking(ctx, frieren.ID); !c.IsZero() {
		t.Error("tracking should be cleared")
	}
}

func TestSettings(t *testing.T) {
	s := newStore(t)
	if st, err := s.Settings(ctx, scope); err != nil || st != (Settings{}) {
		t.Fatalf("unset: got %+v, %v", st, err)
	}

	if set, _ := s.SetChannelIfUnset(ctx, scope, "c1"); !set {
		t.Error("should set an unset channel")
	}
	if set, _ := s.SetChannelIfUnset(ctx, scope, "c2"); set {
		t.Error("shouldn't replace a set channel")
	}
	if err := s.SetTimezone(ctx, scope, "America/New_York"); err != nil {
		t.Fatal(err)
	}
	st, _ := s.Settings(ctx, scope)
	if st.ChannelID != "c1" || st.Timezone != "America/New_York" {
		t.Errorf("got %+v", st)
	}

	s.SetChannel(ctx, scope, "c3")
	if st, _ := s.Settings(ctx, scope); st.ChannelID != "c3" || st.Timezone != "America/New_York" {
		t.Errorf("SetChannel should only change the channel: got %+v", st)
	}

	// A timezone set first leaves the channel unset, so it can still be
	// filled in.
	s.SetTimezone(ctx, other, "Europe/Berlin")
	if set, _ := s.SetChannelIfUnset(ctx, other, "c4"); !set {
		t.Error("an empty channel counts as unset")
	}
}

func TestChannelFailure(t *testing.T) {
	s := newStore(t)
	at := time.Unix(1_800_000_000, 0)
	if err := s.SetChannel(ctx, "guild:1", "c1"); err != nil {
		t.Fatal(err)
	}

	// A failure for a channel that's since been replaced is ignored.
	s.MarkChannelFailed(ctx, "guild:1", "old", ChannelDeleted, at)
	if st, _ := s.Settings(ctx, "guild:1"); st.ChannelError != "" || st.Channel() != "c1" {
		t.Errorf("stale failure recorded: %+v", st)
	}

	s.MarkChannelFailed(ctx, "guild:1", "c1", ChannelPermissions, at)
	st, _ := s.Settings(ctx, "guild:1")
	if st.ChannelError != ChannelPermissions || !st.ChannelErrorAt.Equal(at) || st.Channel() != "" || st.ChannelID != "c1" {
		t.Errorf("after failure: %+v", st)
	}

	// The server is warned once.
	if ok, err := s.TakeChannelWarning(ctx, "guild:1"); !ok || err != nil {
		t.Fatalf("first warning: %v %v", ok, err)
	}
	if ok, _ := s.TakeChannelWarning(ctx, "guild:1"); ok {
		t.Error("warned twice")
	}

	// Working again clears it, and a later failure warns again.
	s.ClearChannelFailure(ctx, "guild:1")
	if st, _ := s.Settings(ctx, "guild:1"); st.ChannelError != "" || st.Channel() != "c1" {
		t.Errorf("after clearing: %+v", st)
	}
	s.MarkChannelFailed(ctx, "guild:1", "c1", ChannelDeleted, at)
	if ok, _ := s.TakeChannelWarning(ctx, "guild:1"); !ok {
		t.Error("a new failure should warn again")
	}

	// Picking a channel clears it too.
	s.SetChannel(ctx, "guild:1", "c2")
	if st, _ := s.Settings(ctx, "guild:1"); st.ChannelError != "" || st.Channel() != "c2" {
		t.Errorf("after a new channel: %+v", st)
	}
	if ok, _ := s.TakeChannelWarning(ctx, "guild:1"); ok {
		t.Error("nothing to warn about")
	}
	if ok, _ := s.TakeChannelWarning(ctx, "guild:none"); ok {
		t.Error("no settings, no warning")
	}
}

func TestGroupChannel(t *testing.T) {
	s := newStore(t)
	s.SetTimezone(ctx, "group:5", "Europe/Berlin")
	if err := s.SetGroupChannel(ctx, "group:5", "g1", "c1"); err != nil {
		t.Fatal(err)
	}
	st, _ := s.Settings(ctx, "group:5")
	if st.Channel() != "c1" || st.ChannelGuild != "g1" || st.Timezone != "Europe/Berlin" {
		t.Errorf("set: %+v", st)
	}
	s.MarkChannelFailed(ctx, "group:5", "c1", ChannelDeleted, at(1))
	s.SetGroupChannel(ctx, "group:5", "g2", "c2")
	if st, _ := s.Settings(ctx, "group:5"); st.Channel() != "c2" || st.ChannelGuild != "g2" || st.ChannelError != "" {
		t.Errorf("replaced: %+v", st)
	}
	s.SetGroupChannel(ctx, "group:5", "g2", "")
	if st, _ := s.Settings(ctx, "group:5"); st.ChannelID != "" || st.ChannelGuild != "" || st.Timezone != "Europe/Berlin" {
		t.Errorf("cleared: %+v", st)
	}
}
