package tmdb

import (
	"context"
	"fmt"
	"net/url"
	"strconv"

	"github.com/elliepup/telliebot/internal/pick"
)

// searchLimit is how many matches a search returns.
const searchLimit = 10

// Search finds titles of the source's kind by name, best matches first.
// Anime is left out, as in picks, since the Anime type covers it. Results
// have no trailer, to keep a search to one request.
func (s source) Search(ctx context.Context, query string) ([]pick.Result, error) {
	q := url.Values{}
	q.Set("query", query)
	q.Set("include_adult", "false")
	q.Set("page", "1")
	var out discoverResponse
	if err := s.c.get(ctx, "/search/"+segment(s.kind), q, &out); err != nil {
		return nil, err
	}
	rs := make([]pick.Result, 0, searchLimit)
	for _, r := range out.Results {
		if len(rs) == searchLimit {
			break
		}
		if !r.Adult && !isAnime(r) {
			rs = append(rs, toResult(s.kind, r))
		}
	}
	return rs, nil
}

// Lookup fetches a title of the source's kind by Result ID, with its
// trailer, and for shows whether more episodes are coming.
func (s source) Lookup(ctx context.Context, id string) (pick.Result, error) {
	n, ok := parseItemID(s.kind, id)
	if !ok {
		return pick.Result{}, fmt.Errorf("tmdb: not a %s ID: %q", s.kind, id)
	}
	if s.kind == pick.Show {
		d, err := s.c.showDetails(ctx, n, "", false)
		if err != nil {
			return pick.Result{}, err
		}
		d.result.ID = n
		res := toResult(pick.Show, d.result)
		res.Ongoing = d.ongoing()
		res.TrailerURL = s.c.trailer(ctx, pick.Show, d.result)
		return res, nil
	}

	var r result
	if err := s.c.get(ctx, "/movie/"+strconv.Itoa(n), nil, &r); err != nil {
		return pick.Result{}, err
	}
	r.ID = n
	res := toResult(pick.Movie, r)
	res.TrailerURL = s.c.trailer(ctx, pick.Movie, r)
	return res, nil
}
