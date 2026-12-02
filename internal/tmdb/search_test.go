package tmdb

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/elliepup/telliebot/internal/pick"
)

// searchServer answers search, details, and videos requests, recording
// each request's path and query.
func searchServer(t *testing.T) (*Client, *[]string) {
	t.Helper()
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path+"?"+r.URL.RawQuery)
		switch {
		case r.URL.Path == "/search/tv":
			fmt.Fprint(w, `{"total_pages":1,"results":[
				{"id":95396,"name":"Severance","first_air_date":"2022-02-17","original_language":"en"},
				{"id":2,"name":"Anime Show","original_language":"ja","genre_ids":[16]},
				{"id":3,"name":"Adult","adult":true}]}`)
		case r.URL.Path == "/search/movie":
			fmt.Fprint(w, `{"total_pages":1,"results":[{"id":603,"title":"The Matrix","release_date":"1999-03-31"}]}`)
		case strings.HasSuffix(r.URL.Path, "/videos"):
			fmt.Fprint(w, `{"results":[{"key":"vid","site":"YouTube","type":"Trailer","official":true}]}`)
		case r.URL.Path == "/tv/95396":
			fmt.Fprint(w, `{"id":95396,"name":"Severance","overview":"Work-life balance.","first_air_date":"2022-02-17","original_language":"en","status":"Returning Series"}`)
		case r.URL.Path == "/movie/603":
			fmt.Fprint(w, `{"id":603,"title":"The Matrix","release_date":"1999-03-31","vote_average":8.2,"original_language":"en"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	c := New("k")
	c.base = srv.URL
	return c, &seen
}

func TestSearchShows(t *testing.T) {
	c, seen := searchServer(t)
	rs, err := c.Shows().(pick.Searcher).Search(context.Background(), "severance")
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 || rs[0].ID != "tmdb:tv:95396" || rs[0].Title != "Severance" || rs[0].Kind != pick.Show {
		t.Errorf("anime and adult results should be dropped: got %+v", rs)
	}
	if q := (*seen)[0]; !strings.Contains(q, "query=severance") || !strings.Contains(q, "include_adult=false") {
		t.Errorf("request: %s", q)
	}
	if len(*seen) != 1 {
		t.Errorf("a search should be one request, made %d", len(*seen))
	}
}

func TestSearchMovies(t *testing.T) {
	c, _ := searchServer(t)
	rs, err := c.Movies().(pick.Searcher).Search(context.Background(), "matrix")
	if err != nil || len(rs) != 1 || rs[0].ID != "tmdb:movie:603" {
		t.Errorf("got %+v, %v", rs, err)
	}
}

func TestLookup(t *testing.T) {
	c, _ := searchServer(t)
	show, err := c.Shows().(pick.Lookuper).Lookup(context.Background(), "tmdb:tv:95396")
	if err != nil {
		t.Fatal(err)
	}
	if show.Title != "Severance" || show.Description != "Work-life balance." || !show.Ongoing || show.TrailerURL != "https://www.youtube.com/watch?v=vid" {
		t.Errorf("show: %+v", show)
	}

	movie, err := c.Movies().(pick.Lookuper).Lookup(context.Background(), "tmdb:movie:603")
	if err != nil {
		t.Fatal(err)
	}
	if movie.Title != "The Matrix" || movie.Ongoing || movie.TrailerURL == "" {
		t.Errorf("movie: %+v", movie)
	}

	if _, err := c.Shows().(pick.Lookuper).Lookup(context.Background(), "tmdb:tv:404"); !errors.Is(err, pick.ErrNoResults) {
		t.Errorf("missing: got %v", err)
	}
	if _, err := c.Shows().(pick.Lookuper).Lookup(context.Background(), "tmdb:movie:603"); err == nil {
		t.Error("a movie ID isn't a show")
	}
}
