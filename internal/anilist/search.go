package anilist

import (
	"context"
	"fmt"

	"github.com/elliepup/telliebot/internal/pick"
)

// searchLimit is how many matches a search returns.
const searchLimit = 10

const searchQuery = `query ($search: String, $perPage: Int) {
  Page(page: 1, perPage: $perPage) {
    media(search: $search, type: ANIME, isAdult: false, sort: SEARCH_MATCH) {` + mediaFields + `
    }
  }
}`

const lookupQuery = `query ($id: Int) {
  Media(id: $id, type: ANIME) {` + mediaFields + `
  }
}`

// Search finds anime by title, best matches first. Every format is
// included, since someone searching by name knows what they want.
func (c *Client) Search(ctx context.Context, query string) ([]pick.Result, error) {
	var data struct {
		Page page `json:"Page"`
	}
	if err := c.post(ctx, searchQuery, map[string]any{"search": query, "perPage": searchLimit}, &data); err != nil {
		return nil, err
	}
	out := make([]pick.Result, 0, len(data.Page.Media))
	for _, m := range data.Page.Media {
		if !m.IsAdult {
			out = append(out, toResult(m))
		}
	}
	return out, nil
}

// Lookup fetches an anime by Result ID, like "anilist:21".
func (c *Client) Lookup(ctx context.Context, id string) (pick.Result, error) {
	n, ok := parseItemID(id)
	if !ok {
		return pick.Result{}, fmt.Errorf("anilist: not an AniList ID: %q", id)
	}
	var data struct {
		Media *media `json:"Media"`
	}
	if err := c.post(ctx, lookupQuery, map[string]any{"id": n}, &data); err != nil {
		return pick.Result{}, err
	}
	if data.Media == nil || data.Media.IsAdult {
		return pick.Result{}, pick.ErrNoResults
	}
	return toResult(*data.Media), nil
}
