package anilist

import (
	"context"
	"errors"
	"testing"

	"github.com/elliepup/telliebot/internal/pick"
)

func TestSearch(t *testing.T) {
	c, vars := airingServer(t, `{"data":{"Page":{"media":[
		{"id":154587,"title":{"romaji":"Sousou no Frieren","english":"Frieren: Beyond Journey's End"},"format":"TV","status":"FINISHED","seasonYear":2023},
		{"id":182255,"title":{"romaji":"Sousou no Frieren 2nd Season"},"format":"TV","status":"RELEASING"},
		{"id":1,"title":{"romaji":"Adult"},"isAdult":true}
	]}}}`)

	rs, err := c.Search(context.Background(), "frieren")
	if err != nil {
		t.Fatal(err)
	}
	if (*vars)["search"] != "frieren" || (*vars)["perPage"] != float64(searchLimit) {
		t.Errorf("variables: %v", *vars)
	}
	if len(rs) != 2 {
		t.Fatalf("adult titles should be dropped: got %d", len(rs))
	}
	if rs[0].ID != "anilist:154587" || rs[0].Title != "Frieren: Beyond Journey's End" || rs[0].Ongoing {
		t.Errorf("first: %+v", rs[0])
	}
	if !rs[1].Ongoing || rs[1].Title != "Sousou no Frieren 2nd Season" {
		t.Errorf("second: %+v", rs[1])
	}
}

func TestLookup(t *testing.T) {
	c, vars := airingServer(t, `{"data":{"Media":{"id":21,"title":{"english":"One Piece"},"format":"TV","status":"RELEASING",
		"trailer":{"id":"abc","site":"youtube"}}}}`)
	r, err := c.Lookup(context.Background(), "anilist:21")
	if err != nil {
		t.Fatal(err)
	}
	if (*vars)["id"] != float64(21) || r.Title != "One Piece" || !r.Ongoing || r.TrailerURL == "" {
		t.Errorf("got %+v (vars %v)", r, *vars)
	}

	gone, _ := airingServer(t, `{"data":{"Media":null}}`)
	if _, err := gone.Lookup(context.Background(), "anilist:21"); !errors.Is(err, pick.ErrNoResults) {
		t.Errorf("missing: got %v", err)
	}
	if _, err := gone.Lookup(context.Background(), "tmdb:tv:1"); err == nil {
		t.Error("want an error for a TMDB ID")
	}
}
