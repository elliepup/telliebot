package anilist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/elliepup/telliebot/internal/pick"
)

func airingServer(t *testing.T, body string) (*Client, *map[string]any) {
	t.Helper()
	var vars map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Variables map[string]any `json:"variables"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		vars = req.Variables
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	c := New()
	c.endpoint = srv.URL
	return c, &vars
}

func TestAiringReturnsUpcomingEpisodes(t *testing.T) {
	c, vars := airingServer(t, `{"data":{"Media":{"status":"RELEASING","airingSchedule":{"nodes":[
		{"episode":7,"airingAt":1767196800},
		{"episode":8,"airingAt":1767801600},
		{"episode":0,"airingAt":1767801600}
	]}}}}`)

	a, err := c.Airing(context.Background(), "anilist:154587")
	if err != nil {
		t.Fatal(err)
	}
	if (*vars)["id"] != float64(154587) {
		t.Errorf("id variable: got %v", (*vars)["id"])
	}
	if a.Ended {
		t.Error("a RELEASING title shouldn't be ended")
	}
	if len(a.Upcoming) != 2 {
		t.Fatalf("want 2 episodes (bad node skipped), got %+v", a.Upcoming)
	}
	e := a.Upcoming[0]
	if e.Number != 7 || e.DateOnly || !e.AirsAt.Equal(time.Unix(1767196800, 0)) {
		t.Errorf("first episode: got %+v", e)
	}
	if e.Label() != "Episode 7" {
		t.Errorf("label: got %q", e.Label())
	}
}

func TestAiringEnded(t *testing.T) {
	cases := []struct {
		status, nodes string
		ended         bool
	}{
		{"FINISHED", ``, true},
		{"CANCELLED", ``, true},
		{"FINISHED", `{"episode":12,"airingAt":1767196800}`, false}, // not caught up yet
		{"HIATUS", ``, false},
		{"NOT_YET_RELEASED", ``, false},
	}
	for _, tc := range cases {
		c, _ := airingServer(t, `{"data":{"Media":{"status":"`+tc.status+`","airingSchedule":{"nodes":[`+tc.nodes+`]}}}}`)
		a, err := c.Airing(context.Background(), "anilist:1")
		if err != nil {
			t.Fatal(err)
		}
		if a.Ended != tc.ended {
			t.Errorf("%s with nodes %q: ended = %v, want %v", tc.status, tc.nodes, a.Ended, tc.ended)
		}
	}
}

func TestAiringRejectsOtherIDs(t *testing.T) {
	if _, err := New().Airing(context.Background(), "tmdb:tv:1"); err == nil {
		t.Error("want an error for a TMDB ID")
	}
}

func TestOngoingSkipsMovies(t *testing.T) {
	m := media{ID: 1, Format: "MOVIE", Status: "NOT_YET_RELEASED"}
	if toResult(m).Ongoing {
		t.Error("an unreleased movie has no episodes to follow")
	}
	m.Format = "TV"
	if !toResult(m).Ongoing {
		t.Error("an unreleased series should be followable")
	}
}

func TestAiringNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"errors":[{"message":"Not Found.","status":404}],"data":{"Media":null}}`)
	}))
	t.Cleanup(srv.Close)
	c := New()
	c.endpoint = srv.URL
	if _, err := c.Airing(context.Background(), "anilist:1"); !errors.Is(err, pick.ErrNoResults) {
		t.Errorf("got %v, want ErrNoResults", err)
	}
}
