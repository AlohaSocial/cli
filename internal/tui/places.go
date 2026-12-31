// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package tui

import (
	"net/url"
	"strings"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/store"
)

// PlaceKind is what a sidebar place shows.
type PlaceKind int

// The kinds of places.
const (
	PlaceFeed PlaceKind = iota
	PlaceActivities
	PlaceMessages
	PlaceDiscover
	PlaceModeration
	PlaceSearch
	PlaceAccount
)

// Place is one entry of the sidebar (or a temporary view like a tag feed).
type Place struct {
	Kind    PlaceKind
	Title   string
	Path    string
	Query   url.Values
	Section string // caption the place is grouped under ("Lists", "Tags")
	// Filter keeps only some posts (client-side Photos, Videos and Shorts on other servers).
	Filter func(*api.Status) bool
}

// Key identifies a place.
func (p Place) Key() string {
	return p.Title + "|" + p.Path + "?" + p.Query.Encode()
}

// FilterContext is where the viewer's filters apply in this place; "" where
// none do (search, Discover, moderation).
func (p Place) FilterContext() string {
	switch {
	case p.Kind == PlaceActivities:
		return api.FilterNotifications
	case p.Kind == PlaceMessages:
		return api.FilterThread
	case p.Kind != PlaceFeed:
		return ""
	case strings.HasPrefix(p.Path, "/api/v1/accounts/"):
		return api.FilterAccount
	case p.Path == "/api/v1/timelines/home", p.Path == "/api/v1/timelines/interests", strings.HasPrefix(p.Path, "/api/v1/timelines/list/"):
		return api.FilterHome
	}
	return api.FilterPublic
}

// Live says whether new posts arrive in this place.
func (p Place) Live() bool { return p.Kind == PlaceFeed }

func hasMedia(kinds ...string) func(*api.Status) bool {
	return func(s *api.Status) bool {
		for _, m := range s.Shown().MediaAttachments {
			for _, k := range kinds {
				if m.Type == k {
					return true
				}
			}
		}
		return false
	}
}

// basePlaces are the fixed sidebar places for an account.
func basePlaces(acct *store.Account) []Place {
	aloha := acct != nil && acct.Info.IsAloha
	ps := []Place{{Kind: PlaceFeed, Title: "My Feed", Path: "/api/v1/timelines/home"}}
	if aloha && acct.Info.ForYou {
		ps = append(ps, Place{Kind: PlaceFeed, Title: "For you", Path: "/api/v1/timelines/interests"})
	}
	ps = append(ps,
		Place{Kind: PlaceFeed, Title: "Local", Path: "/api/v1/timelines/public", Query: url.Values{"local": {"true"}}},
		Place{Kind: PlaceFeed, Title: "Global", Path: "/api/v1/timelines/public"},
	)
	photos := Place{Kind: PlaceFeed, Title: "Photos", Path: "/api/v1/timelines/home", Query: url.Values{"only_media": {"true"}}}
	videos := Place{Kind: PlaceFeed, Title: "Videos", Path: "/api/v1/timelines/home", Query: url.Values{"only_media": {"true"}}}
	if aloha {
		photos.Query.Set("media_type", "visual")
		videos.Query.Set("only_video", "true")
	} else {
		photos.Filter = hasMedia("image", "gifv", "video")
		videos.Filter = hasMedia("video", "gifv")
	}
	shorts := Place{Kind: PlaceFeed, Title: "Shorts", Path: "/api/v1/timelines/home"}
	shorts.Query, shorts.Filter = api.ShortsFeed(aloha)
	ps = append(ps, photos, videos, shorts,
		Place{Kind: PlaceActivities, Title: "Activities", Path: "/api/v1/notifications"},
		Place{Kind: PlaceMessages, Title: "Direct messages", Path: "/api/v1/conversations"},
		Place{Kind: PlaceDiscover, Title: "Discover"},
	)
	return ps
}

func listPlace(l api.List) Place {
	return Place{Kind: PlaceFeed, Title: l.Title, Path: "/api/v1/timelines/list/" + url.PathEscape(string(l.ID)), Section: "Lists"}
}

func tagPlace(tag string) Place {
	tag = strings.TrimPrefix(tag, "#")
	return Place{Kind: PlaceFeed, Title: "#" + tag, Path: "/api/v1/timelines/tag/" + url.PathEscape(tag), Section: "Tags"}
}

func moderationPlace() Place {
	return Place{Kind: PlaceModeration, Title: "Moderation", Path: "/api/v1/admin/reports", Section: "Moderation"}
}

func accountPlace(a *api.Account) Place {
	return Place{Kind: PlaceFeed, Title: "@" + a.Acct, Path: "/api/v1/accounts/" + url.PathEscape(string(a.ID)) + "/statuses"}
}

func hasAdminScope(scopes string) bool {
	for _, s := range strings.Fields(scopes) {
		if s == "admin" || strings.HasPrefix(s, "admin:") {
			return true
		}
	}
	return false
}
