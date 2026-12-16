// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package mocktest

// Maya is the signed-in account of the fixtures.
var Maya = map[string]any{
	"id": "1", "username": "maya", "acct": "maya", "display_name": "Maya Lindqvist",
	"note": "<p>Photographer. Mountains, lakes, first light.</p>", "url": "https://cloud.example/@maya",
	"followers_count": 128, "following_count": 64, "statuses_count": 42, "created_at": "2025-03-01T00:00:00Z",
}

// Aiko is another account.
var Aiko = map[string]any{
	"id": "2", "username": "aiko", "acct": "aiko", "display_name": "Aiko Tanaka", "url": "https://cloud.example/@aiko",
	"followers_count": 1200,
}

// Tomas is a remote account.
var Tomas = map[string]any{
	"id": "3", "username": "tomas", "acct": "tomas@social.example", "display_name": "Tomás Herrera", "url": "https://social.example/@tomas",
	"followers_count": 15,
}

// Status builds a status entity.
func Status(id string, acct map[string]any, html, created string) map[string]any {
	return map[string]any{
		"id": id, "uri": "https://cloud.example/statuses/" + id, "url": "https://cloud.example/@" + acct["username"].(string) + "/" + id,
		"created_at": created, "account": acct, "content": html, "visibility": "public",
		"media_attachments": []any{}, "mentions": []any{}, "tags": []any{}, "emojis": []any{},
		"replies_count": 0, "reblogs_count": 0, "favourites_count": 0,
		"favourited": false, "reblogged": false, "bookmarked": false,
	}
}

// Timeline is the home feed of the fixtures, newest first.
func Timeline() []map[string]any {
	s1 := Status("105", Aiko, `<p>Morning mist on the lake, before anyone else was up. <a href="https://cloud.example/tags/hiking" class="mention hashtag">#<span>hiking</span></a></p>`, "2026-12-16T09:00:00Z")
	s1["media_attachments"] = []any{map[string]any{"id": "m1", "type": "image", "url": "https://cloud.example/media/m1.jpg",
		"preview_url": "https://cloud.example/media/m1-small.jpg", "description": "A misty lake with blue mountains"}}
	s1["favourites_count"] = 12
	s1["reblogs_count"] = 3

	inner := Status("104", Maya, `<p>First frost this morning, and the whole valley turned copper.</p>`, "2026-12-15T07:30:00Z")
	boost := Status("103", Tomas, "", "2026-12-16T08:00:00Z")
	boost["reblog"] = inner

	s3 := Status("102", Tomas, `<p>Read this: <a href="https://evil.example/login">bank.example/login</a></p>`, "2026-12-14T12:00:00Z")
	s3["spoiler_text"] = "Phishing example"

	s4 := Status("101", Aiko, `<p>Tea or coffee?</p>`, "2026-12-13T12:00:00Z")
	s4["poll"] = map[string]any{"id": "p1", "expired": true, "multiple": false, "votes_count": 10,
		"options": []any{map[string]any{"title": "Tea", "votes_count": 7}, map[string]any{"title": "Coffee", "votes_count": 3}}}
	return []map[string]any{s1, boost, s3, s4}
}

func findStatus(id string) map[string]any {
	for _, s := range Timeline() {
		if s["id"] == id {
			return s
		}
		if r, ok := s["reblog"].(map[string]any); ok && r["id"] == id {
			return r
		}
	}
	return nil
}

// Notifications are Maya's Activities.
func Notifications() []map[string]any {
	return []map[string]any{
		{"id": "n2", "type": "favourite", "created_at": "2026-12-16T09:30:00Z", "account": Aiko, "status": Status("104", Maya, "<p>First frost</p>", "2026-12-15T07:30:00Z")},
		{"id": "n1", "type": "follow", "created_at": "2026-12-16T08:30:00Z", "account": Tomas},
	}
}
