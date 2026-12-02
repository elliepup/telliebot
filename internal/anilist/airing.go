package anilist

import (
	"context"
	"fmt"
	"time"

	"github.com/elliepup/telliebot/internal/pick"
)

// airingQuery fetches a title's status and its next unaired episodes.
// AniList usually schedules a few weeks ahead.
const airingQuery = `query ($id: Int) {
  Media(id: $id, type: ANIME) {
    status
    airingSchedule(notYetAired: true, perPage: 25) {
      nodes { episode airingAt }
    }
  }
}`

type airingData struct {
	Media *struct {
		Status         string `json:"status"`
		AiringSchedule struct {
			Nodes []struct {
				Episode  int   `json:"episode"`
				AiringAt int64 `json:"airingAt"` // Unix seconds
			} `json:"nodes"`
		} `json:"airingSchedule"`
	} `json:"Media"`
}

// Airing returns the upcoming episodes of an anime (a Result ID like
// "anilist:21"), with exact air times.
func (c *Client) Airing(ctx context.Context, id string) (pick.Airing, error) {
	n, ok := parseItemID(id)
	if !ok {
		return pick.Airing{}, fmt.Errorf("anilist: not an AniList ID: %q", id)
	}
	var data airingData
	if err := c.post(ctx, airingQuery, map[string]any{"id": n}, &data); err != nil {
		return pick.Airing{}, err
	}
	if data.Media == nil {
		return pick.Airing{}, pick.ErrNoResults
	}

	var out pick.Airing
	for _, node := range data.Media.AiringSchedule.Nodes {
		if node.Episode <= 0 || node.AiringAt <= 0 {
			continue
		}
		out.Upcoming = append(out.Upcoming, pick.Episode{
			Number: node.Episode,
			AirsAt: time.Unix(node.AiringAt, 0).UTC(),
		})
	}
	// A FINISHED title can still list an episode or two that AniList hasn't
	// caught up on, so it only counts as ended once nothing is scheduled.
	out.Ended = !ongoing(data.Media.Status) && len(out.Upcoming) == 0
	return out, nil
}
