package tmdb

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/elliepup/telliebot/internal/pick"
)

// showSource is the TV source, which can also report upcoming episodes.
type showSource struct{ source }

// Airing returns a show's next episode. TMDB only knows the air date, not
// the time, and only the next episode, not the ones after it.
func (s showSource) Airing(ctx context.Context, id string) (pick.Airing, error) {
	n, ok := parseItemID(pick.Show, id)
	if !ok {
		return pick.Airing{}, fmt.Errorf("tmdb: not a show ID: %q", id)
	}
	d, err := s.c.showDetails(ctx, n, "", false)
	if err != nil {
		return pick.Airing{}, err
	}
	var out pick.Airing
	if e, ok := d.nextEpisode(); ok {
		out.Upcoming = []pick.Episode{e}
	}
	out.Ended = !d.ongoing()
	return out, nil
}

// showDetails is the part of /tv/{id} telliebot uses. The embedded result
// holds the fields /tv/{id} shares with discover (genre_ids aside).
type showDetails struct {
	result
	// Status is one of Returning Series, Planned, In Production, Pilot,
	// Ended, or Canceled.
	Status      string `json:"status"`
	NextEpisode *struct {
		AirDate       string `json:"air_date"` // YYYY-MM-DD
		EpisodeNumber int    `json:"episode_number"`
		SeasonNumber  int    `json:"season_number"`
		Name          string `json:"name"`
	} `json:"next_episode_to_air"`
	Videos struct {
		Results []video `json:"results"`
	} `json:"videos"` // only with append_to_response=videos
}

// ongoing reports whether more episodes are expected. A scheduled episode
// counts even if the status hasn't caught up (a revived show).
func (d showDetails) ongoing() bool {
	if _, ok := d.nextEpisode(); ok {
		return true
	}
	return d.Status != "Ended" && d.Status != "Canceled"
}

// nextEpisode returns the scheduled next episode, if TMDB has a usable date.
func (d showDetails) nextEpisode() (pick.Episode, bool) {
	ne := d.NextEpisode
	if ne == nil || ne.EpisodeNumber <= 0 {
		return pick.Episode{}, false
	}
	day, err := time.Parse(time.DateOnly, ne.AirDate)
	if err != nil {
		return pick.Episode{}, false
	}
	season := ne.SeasonNumber
	if season == 0 {
		season = pick.SpecialsSeason
	}
	return pick.Episode{
		Season:   season,
		Number:   ne.EpisodeNumber,
		Name:     ne.Name,
		AirsAt:   day, // midnight UTC
		DateOnly: true,
	}, true
}

// showDetails fetches /tv/{id}, with its videos appended when withVideos is
// set (lang is the show's original language, for picking trailers).
func (c *Client) showDetails(ctx context.Context, id int, lang string, withVideos bool) (showDetails, error) {
	q := url.Values{}
	if withVideos {
		q.Set("append_to_response", "videos")
		q.Set("include_video_language", videoLanguages(lang))
	}
	var d showDetails
	err := c.get(ctx, "/tv/"+strconv.Itoa(id), q, &d)
	return d, err
}
