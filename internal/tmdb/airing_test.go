package tmdb

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/elliepup/telliebot/internal/mood"
	"github.com/elliepup/telliebot/internal/pick"
)

func detailsServer(t *testing.T, body string, seen *[]*http.Request) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			*seen = append(*seen, r)
		}
		if r.URL.Path == "/discover/tv" {
			fmt.Fprint(w, `{"total_pages":1,"results":[{"id":42,"name":"Severance","vote_average":8.4,"vote_count":900,"original_language":"en"}]}`)
			return
		}
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	c := New("k")
	c.base = srv.URL
	return c
}

func TestShowsAreAiringSources(t *testing.T) {
	c := New("k")
	if _, ok := c.Shows().(pick.AiringSource); !ok {
		t.Error("shows should be an AiringSource")
	}
	if _, ok := c.Shows().(pick.Recommender); !ok {
		t.Error("shows should still be a Recommender")
	}
	if _, ok := c.Movies().(pick.AiringSource); ok {
		t.Error("movies have no episodes to follow")
	}
}

func TestAiringNextEpisode(t *testing.T) {
	var reqs []*http.Request
	c := detailsServer(t, `{"status":"Returning Series","next_episode_to_air":
		{"air_date":"2027-01-16","episode_number":3,"season_number":3,"name":"Who Is Alive?"}}`, &reqs)

	a, err := c.Shows().(pick.AiringSource).Airing(context.Background(), "tmdb:tv:95396")
	if err != nil {
		t.Fatal(err)
	}
	if got := reqs[0].URL.Path; got != "/tv/95396" {
		t.Errorf("path: got %q", got)
	}
	if reqs[0].URL.Query().Has("append_to_response") {
		t.Error("airing lookups don't need videos")
	}
	if a.Ended || len(a.Upcoming) != 1 {
		t.Fatalf("got %+v", a)
	}
	e := a.Upcoming[0]
	want := time.Date(2027, 1, 16, 0, 0, 0, 0, time.UTC)
	if !e.DateOnly || !e.AirsAt.Equal(want) || e.Season != 3 || e.Number != 3 || e.Name != "Who Is Alive?" {
		t.Errorf("episode: got %+v", e)
	}
	if e.Label() != "S3E3" {
		t.Errorf("label: got %q", e.Label())
	}
}

func TestAiringEndedAndOngoing(t *testing.T) {
	cases := []struct {
		body         string
		ended        bool
		wantUpcoming int
	}{
		{`{"status":"Ended"}`, true, 0},
		{`{"status":"Canceled","next_episode_to_air":null}`, true, 0},
		{`{"status":"Returning Series"}`, false, 0}, // between seasons
		{`{"status":"Ended","next_episode_to_air":{"air_date":"2027-02-01","episode_number":1,"season_number":5}}`, false, 1},
		{`{"status":"In Production","next_episode_to_air":{"air_date":"","episode_number":1,"season_number":1}}`, false, 0},
	}
	for _, tc := range cases {
		c := detailsServer(t, tc.body, nil)
		a, err := c.Shows().(pick.AiringSource).Airing(context.Background(), "tmdb:tv:1")
		if err != nil {
			t.Fatal(err)
		}
		if a.Ended != tc.ended || len(a.Upcoming) != tc.wantUpcoming {
			t.Errorf("%s: got ended=%v upcoming=%d", tc.body, a.Ended, len(a.Upcoming))
		}
	}
}

func TestShowPickUsesDetailsForTrailerAndOngoing(t *testing.T) {
	var reqs []*http.Request
	c := detailsServer(t, `{"status":"Returning Series","videos":{"results":[
		{"key":"abc","site":"YouTube","type":"Trailer","official":true,"iso_639_1":"en"}]}}`, &reqs)

	res, err := c.Shows().Pick(context.Background(), mood.Surprise, pick.ParseFilters("", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Ongoing {
		t.Error("a returning series should be ongoing")
	}
	if res.TrailerURL != "https://www.youtube.com/watch?v=abc" {
		t.Errorf("trailer: got %q", res.TrailerURL)
	}
	if len(reqs) != 2 {
		t.Fatalf("want discover + one details request, got %d", len(reqs))
	}
	if q := reqs[1].URL.Query(); reqs[1].URL.Path != "/tv/42" || q.Get("append_to_response") != "videos" || q.Get("include_video_language") != "en,null" {
		t.Errorf("details request: got %s", reqs[1].URL)
	}
}

func TestAiringSpecialAndNotFound(t *testing.T) {
	c := detailsServer(t, `{"status":"Returning Series","next_episode_to_air":{"air_date":"2027-01-16","episode_number":3,"season_number":0}}`, nil)
	a, err := c.Shows().(pick.AiringSource).Airing(context.Background(), "tmdb:tv:1")
	if err != nil || len(a.Upcoming) != 1 || a.Upcoming[0].Label() != "Special 3" {
		t.Errorf("special: got %+v, %v", a, err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"success":false,"status_code":34}`)
	}))
	t.Cleanup(srv.Close)
	gone := New("k")
	gone.base = srv.URL
	if _, err := gone.Shows().(pick.AiringSource).Airing(context.Background(), "tmdb:tv:1"); !errors.Is(err, pick.ErrNoResults) {
		t.Errorf("404: got %v, want ErrNoResults", err)
	}
}
