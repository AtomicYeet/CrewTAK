package wisdot

import (
	"context"
	"net/url"
	"sort"
	"strings"
)

// View is one picture from a camera (some poles have several).
type View struct {
	ID          int    `json:"id"`
	Description string `json:"description"`
	VideoURL    string `json:"videoUrl"`
	PageURL     string `json:"pageUrl"`
}

// Camera is one camera site, nearest first in the list.
type Camera struct {
	ID        int     `json:"id"`
	Roadway   string  `json:"roadway"`
	Direction string  `json:"direction"`
	Location  string  `json:"location"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Miles     float64 `json:"miles"`
	Views     []View  `json:"views"`
}

// rawCamera is a camera as 511WI sends it.
type rawCamera struct {
	ID        int     `json:"Id"`
	Roadway   string  `json:"Roadway"`
	Direction string  `json:"Direction"`
	Location  string  `json:"Location"`
	Latitude  float64 `json:"Latitude"`
	Longitude float64 `json:"Longitude"`
	Views     []struct {
		ID          int    `json:"Id"`
		URL         string `json:"Url"`
		Status      string `json:"Status"`
		Description string `json:"Description"`
		VideoURL    string `json:"VideoUrl"`
	} `json:"Views"`
}

// webLink returns s if it's an https address, otherwise "".
func webLink(s string) string {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return ""
	}
	return u.String()
}

// nearbyCameras keeps the cameras within `miles` of the airport that have at
// least one view switched on, nearest first.
func nearbyCameras(raw []rawCamera, miles float64) []Camera {
	out := []Camera{}
	for _, r := range raw {
		d := fromStation(r.Latitude, r.Longitude)
		if d > miles {
			continue
		}
		cam := Camera{
			ID: r.ID, Roadway: strings.TrimSpace(r.Roadway), Direction: r.Direction,
			Location: strings.TrimSpace(r.Location), Latitude: r.Latitude, Longitude: r.Longitude,
			Miles: tenth(d), Views: []View{},
		}
		for _, v := range r.Views {
			view := View{ID: v.ID, Description: strings.TrimSpace(v.Description), VideoURL: webLink(v.VideoURL), PageURL: webLink(v.URL)}
			if !strings.EqualFold(v.Status, "Enabled") || (view.VideoURL == "" && view.PageURL == "") {
				continue
			}
			cam.Views = append(cam.Views, view)
		}
		if len(cam.Views) > 0 {
			out = append(out, cam)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Miles < out[j].Miles })
	return out
}

// Cameras near the airport, nearest first.
func (c *Client) Cameras(key string) Result[[]Camera] {
	return c.cameras.get(c, key, func(ctx context.Context, key string) ([]Camera, error) {
		raw, err := getList[rawCamera](ctx, c, key, "/api/v2/get/cameras")
		if err != nil {
			return nil, err
		}
		return nearbyCameras(raw, CameraMiles), nil
	})
}
