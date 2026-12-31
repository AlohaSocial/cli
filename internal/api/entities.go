// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package api

import (
	"encoding/json"
	"net/url"
	"strconv"
	"time"
)

// ID is a Mastodon id: a string on the wire, though some servers send numbers.
type ID string

// UnmarshalJSON accepts both strings and numbers.
func (i *ID) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*i = ID(s)
		return nil
	}
	if string(b) == "null" {
		*i = ""
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*i = ID(n.String())
	return nil
}

// Int64 is an integer that some servers send as a string.
type Int64 int64

// UnmarshalJSON accepts both numbers and digit strings.
func (n *Int64) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		v, _ := strconv.ParseInt(s, 10, 64)
		*n = Int64(v)
		return nil
	}
	var v float64
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*n = Int64(v)
	return nil
}

// Emoji is a custom emoji.
type Emoji struct {
	Shortcode string `json:"shortcode"`
	URL       string `json:"url"`
}

// Field is a profile metadata pair.
type Field struct {
	Name       string `json:"name"`
	Value      string `json:"value"`
	VerifiedAt string `json:"verified_at"`
}

// Account is a person or a bot.
type Account struct {
	ID             ID        `json:"id"`
	Username       string    `json:"username"`
	Acct           string    `json:"acct"`
	DisplayName    string    `json:"display_name"`
	Locked         bool      `json:"locked"`
	Bot            bool      `json:"bot"`
	Group          bool      `json:"group"`
	Discoverable   *bool     `json:"discoverable"`
	CreatedAt      time.Time `json:"created_at"`
	Note           string    `json:"note"`
	URL            string    `json:"url"`
	Avatar         string    `json:"avatar"`
	AvatarStatic   string    `json:"avatar_static"`
	Header         string    `json:"header"`
	FollowersCount Int64     `json:"followers_count"`
	FollowingCount Int64     `json:"following_count"`
	StatusesCount  Int64     `json:"statuses_count"`
	LastStatusAt   string    `json:"last_status_at"`
	Emojis         []Emoji   `json:"emojis"`
	Fields         []Field   `json:"fields"`
	Moved          *Account  `json:"moved"`
	Source         *struct {
		Privacy   string  `json:"privacy"`
		Sensitive bool    `json:"sensitive"`
		Language  string  `json:"language"`
		Note      string  `json:"note"`
		Fields    []Field `json:"fields"`
	} `json:"source"`
}

// Name is the display name, or the username when there is none.
func (a *Account) Name() string {
	if a == nil {
		return ""
	}
	if a.DisplayName != "" {
		return a.DisplayName
	}
	return a.Username
}

// Meta is the size information of a media attachment.
type Meta struct {
	Original *struct {
		Width    int     `json:"width"`
		Height   int     `json:"height"`
		Duration float64 `json:"duration"`
		Aspect   float64 `json:"aspect"`
	} `json:"original"`
	Width    float64 `json:"width"`
	Height   float64 `json:"height"`
	Duration float64 `json:"duration"`
	Aspect   float64 `json:"aspect"`
}

// measure is the length in seconds and the width-to-height ratio, 0 where the
// server does not say.
func (m *Meta) measure() (duration, aspect float64) {
	if m == nil {
		return 0, 0
	}
	duration, aspect = m.Duration, m.Aspect
	w, h := m.Width, m.Height
	if o := m.Original; o != nil {
		if o.Width > 0 && o.Height > 0 {
			w, h = float64(o.Width), float64(o.Height)
		}
		if duration <= 0 {
			duration = o.Duration
		}
		if o.Aspect > 0 {
			aspect = o.Aspect
		}
	}
	if w > 0 && h > 0 {
		aspect = w / h
	}
	return duration, aspect
}

// Attachment is a picture, video, audio file or document.
type Attachment struct {
	ID          ID     `json:"id"`
	Type        string `json:"type"` // image, gifv, video, audio, unknown
	URL         string `json:"url"`
	PreviewURL  string `json:"preview_url"`
	RemoteURL   string `json:"remote_url"`
	Description string `json:"description"`
	Blurhash    string `json:"blurhash"`
	Meta        *Meta  `json:"meta"`
}

// Mention is an account named in a post.
type Mention struct {
	ID       ID     `json:"id"`
	Username string `json:"username"`
	Acct     string `json:"acct"`
	URL      string `json:"url"`
}

// Tag is a hashtag.
type Tag struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	Following *bool  `json:"following"`
	History   []struct {
		Day      string `json:"day"`
		Uses     string `json:"uses"`
		Accounts string `json:"accounts"`
	} `json:"history"`
}

// PollOption is one choice.
type PollOption struct {
	Title      string `json:"title"`
	VotesCount *Int64 `json:"votes_count"`
}

// Poll is attached to a post.
type Poll struct {
	ID          ID           `json:"id"`
	ExpiresAt   *time.Time   `json:"expires_at"`
	Expired     bool         `json:"expired"`
	Multiple    bool         `json:"multiple"`
	VotesCount  Int64        `json:"votes_count"`
	VotersCount *Int64       `json:"voters_count"`
	Options     []PollOption `json:"options"`
	Voted       bool         `json:"voted"`
	OwnVotes    []int        `json:"own_votes"`
}

// Card is a link preview.
type Card struct {
	URL          string `json:"url"`
	Title        string `json:"title"`
	Description  string `json:"description"`
	ProviderName string `json:"provider_name"`
	Image        string `json:"image"`
}

// Status is a post.
type Status struct {
	ID                 ID             `json:"id"`
	URI                string         `json:"uri"`
	URL                string         `json:"url"`
	CreatedAt          time.Time      `json:"created_at"`
	EditedAt           *time.Time     `json:"edited_at"`
	Account            Account        `json:"account"`
	Content            string         `json:"content"`
	Text               string         `json:"text"`
	Visibility         string         `json:"visibility"`
	Sensitive          bool           `json:"sensitive"`
	SpoilerText        string         `json:"spoiler_text"`
	MediaAttachments   []Attachment   `json:"media_attachments"`
	Mentions           []Mention      `json:"mentions"`
	Tags               []Tag          `json:"tags"`
	Emojis             []Emoji        `json:"emojis"`
	ReblogsCount       Int64          `json:"reblogs_count"`
	FavouritesCount    Int64          `json:"favourites_count"`
	RepliesCount       Int64          `json:"replies_count"`
	InReplyToID        ID             `json:"in_reply_to_id"`
	InReplyToAccountID ID             `json:"in_reply_to_account_id"`
	Reblog             *Status        `json:"reblog"`
	Quote              *QuoteRef      `json:"quote"`
	Poll               *Poll          `json:"poll"`
	Card               *Card          `json:"card"`
	Language           string         `json:"language"`
	Favourited         bool           `json:"favourited"`
	Reblogged          bool           `json:"reblogged"`
	Muted              bool           `json:"muted"`
	Bookmarked         bool           `json:"bookmarked"`
	Pinned             bool           `json:"pinned"`
	Filtered           []FilterResult `json:"filtered"`
	Application        *struct {
		Name string `json:"name"`
	} `json:"application"`
}

// QuoteRef is Mastodon 4.4's quote wrapper; older shapes put the status directly.
type QuoteRef struct {
	State  string  `json:"state"`
	Status *Status `json:"quoted_status"`
}

// UnmarshalJSON accepts both {state, quoted_status} and a bare status.
func (q *QuoteRef) UnmarshalJSON(b []byte) error {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(b, &probe); err != nil {
		return nil
	}
	if _, ok := probe["quoted_status"]; ok {
		type plain QuoteRef
		var p plain
		if err := json.Unmarshal(b, &p); err != nil {
			return err
		}
		*q = QuoteRef(p)
		return nil
	}
	if _, ok := probe["content"]; ok {
		var s Status
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		q.State = "accepted"
		q.Status = &s
	}
	return nil
}

// Shown is the post whose content is displayed: the boosted one for a boost.
func (s *Status) Shown() *Status {
	if s.Reblog != nil {
		return s.Reblog
	}
	return s
}

// What counts as a short, as on the server: a single video of at most three
// minutes that is no wider than it is high.
const (
	shortMaxSeconds = 180
	shortMaxAspect  = 1.0
)

// IsShort says whether the post is a short video. known is false when the
// video's length or size is missing, so nobody can tell.
func (s *Status) IsShort() (short, known bool) {
	ms := s.Shown().MediaAttachments
	if len(ms) != 1 || ms[0].Type != "video" {
		return false, true
	}
	duration, aspect := ms[0].Meta.measure()
	if duration > shortMaxSeconds || aspect > shortMaxAspect {
		return false, true
	}
	known = duration > 0 && aspect > 0
	return known, known
}

// ShortsFeed narrows a timeline to the Shorts: the parameters to ask with and
// what to keep of the answer. Aloha Social narrows itself since 1.0; an older
// one ignores only_short and sends every post with media. Other servers send
// everything, and a video they do not describe is left out.
func ShortsFeed(aloha bool) (url.Values, func(*Status) bool) {
	q := url.Values{"only_media": {"true"}}
	if !aloha {
		return q, func(s *Status) bool { short, _ := s.IsShort(); return short }
	}
	q.Set("only_short", "true")
	return q, func(s *Status) bool { short, known := s.IsShort(); return short || !known }
}

// FilterResult is one of the viewer's filters that matched a post. The server
// finds the match; hiding or warning is left to the client.
type FilterResult struct {
	Filter Filter `json:"filter"`
}

// Contexts a filter can apply to, as Mastodon names them.
const (
	FilterHome          = "home"
	FilterNotifications = "notifications"
	FilterPublic        = "public"
	FilterThread        = "thread"
	FilterAccount       = "account"
)

// Filter actions, from mild to strict.
const (
	FilterActionBlur = "blur" // hide the media only
	FilterActionWarn = "warn"
	FilterActionHide = "hide"
)

// FilteredIn is the strictest filter action that applies to the post in a
// context, and the title of its filter; "" when nothing applies. Servers list
// every match and leave the context to the client.
func (s *Status) FilteredIn(context string) (action, title string) {
	if s == nil || context == "" {
		return "", ""
	}
	rank := map[string]int{"": 0, FilterActionBlur: 1, FilterActionWarn: 2, FilterActionHide: 3}
	results := s.Filtered
	if s.Reblog != nil {
		results = append(append([]FilterResult{}, results...), s.Reblog.Filtered...)
	}
	for _, r := range results {
		applies := len(r.Filter.Context) == 0
		for _, c := range r.Filter.Context {
			applies = applies || c == context
		}
		if !applies {
			continue
		}
		a := r.Filter.FilterAction
		if rank[a] == 0 {
			a = FilterActionWarn // an action newer than this client: show less, not more
		}
		if rank[a] > rank[action] {
			action, title = a, r.Filter.Title
		}
	}
	return action, title
}

// HiddenIn says whether a filter hides the post completely in a context.
func (s *Status) HiddenIn(context string) bool {
	action, _ := s.FilteredIn(context)
	return action == FilterActionHide
}

// Context is a thread around one post.
type Context struct {
	Ancestors   []Status `json:"ancestors"`
	Descendants []Status `json:"descendants"`
}

// Notification is one entry in Activities.
type Notification struct {
	ID        ID        `json:"id"`
	Type      string    `json:"type"`
	CreatedAt time.Time `json:"created_at"`
	Account   Account   `json:"account"`
	Status    *Status   `json:"status"`
	Report    *struct {
		ID       ID     `json:"id"`
		Category string `json:"category"`
		Comment  string `json:"comment"`
	} `json:"report"`
}

// Conversation is a direct-message thread.
type Conversation struct {
	ID         ID        `json:"id"`
	Unread     bool      `json:"unread"`
	Accounts   []Account `json:"accounts"`
	LastStatus *Status   `json:"last_status"`
}

// Relationship is how the viewer relates to one account.
type Relationship struct {
	ID                  ID     `json:"id"`
	Following           bool   `json:"following"`
	ShowingReblogs      bool   `json:"showing_reblogs"`
	Notifying           bool   `json:"notifying"`
	FollowedBy          bool   `json:"followed_by"`
	Blocking            bool   `json:"blocking"`
	BlockedBy           bool   `json:"blocked_by"`
	Muting              bool   `json:"muting"`
	MutingNotifications bool   `json:"muting_notifications"`
	Requested           bool   `json:"requested"`
	DomainBlocking      bool   `json:"domain_blocking"`
	Endorsed            bool   `json:"endorsed"`
	Note                string `json:"note"`
}

// List is a named set of accounts.
type List struct {
	ID            ID     `json:"id"`
	Title         string `json:"title"`
	RepliesPolicy string `json:"replies_policy"`
	Exclusive     bool   `json:"exclusive"`
}

// SearchResults is /api/v2/search.
type SearchResults struct {
	Accounts []Account `json:"accounts"`
	Statuses []Status  `json:"statuses"`
	Hashtags []Tag     `json:"hashtags"`
}

// ScheduledStatus is a post waiting to go out.
type ScheduledStatus struct {
	ID          ID        `json:"id"`
	ScheduledAt time.Time `json:"scheduled_at"`
	Params      struct {
		Text        string `json:"text"`
		Visibility  string `json:"visibility"`
		SpoilerText string `json:"spoiler_text"`
		InReplyToID ID     `json:"in_reply_to_id"`
	} `json:"params"`
	MediaAttachments []Attachment `json:"media_attachments"`
}

// FilterKeyword is a v2 filter keyword.
type FilterKeyword struct {
	ID        ID     `json:"id"`
	Keyword   string `json:"keyword"`
	WholeWord bool   `json:"whole_word"`
}

// Filter is a v2 keyword filter.
type Filter struct {
	ID           ID              `json:"id"`
	Title        string          `json:"title"`
	Context      []string        `json:"context"`
	ExpiresAt    *time.Time      `json:"expires_at"`
	FilterAction string          `json:"filter_action"`
	Keywords     []FilterKeyword `json:"keywords"`
}

// Collection is an Aloha collection of posts.
type Collection struct {
	ID          ID     `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Visibility  string `json:"visibility"`
	ItemsCount  Int64  `json:"items_count"`
	PostCount   Int64  `json:"post_count"`
	Size        Int64  `json:"size"`
	UpdatedAt   string `json:"updated_at"`
}

// Instance is /api/v2/instance, reduced to what the CLI reads.
type Instance struct {
	Domain      string         `json:"domain"`
	URI         string         `json:"uri"`
	Title       string         `json:"title"`
	Version     string         `json:"version"`
	Description string         `json:"description"`
	SourceURL   string         `json:"source_url"`
	APIVersions map[string]int `json:"api_versions"`
	Usage       struct {
		Users struct {
			ActiveMonth Int64 `json:"active_month"`
		} `json:"users"`
	} `json:"usage"`
	Configuration struct {
		URLs struct {
			Streaming string `json:"streaming"`
		} `json:"urls"`
		Statuses struct {
			MaxCharacters       int `json:"max_characters"`
			MaxMediaAttachments int `json:"max_media_attachments"`
		} `json:"statuses"`
		MediaAttachments struct {
			SupportedMimeTypes []string `json:"supported_mime_types"`
			ImageSizeLimit     int64    `json:"image_size_limit"`
			VideoSizeLimit     int64    `json:"video_size_limit"`
		} `json:"media_attachments"`
		Polls struct {
			MaxOptions             int `json:"max_options"`
			MaxCharactersPerOption int `json:"max_characters_per_option"`
			MinExpiration          int `json:"min_expiration"`
			MaxExpiration          int `json:"max_expiration"`
		} `json:"polls"`
		Interests *struct {
			Enabled bool `json:"enabled"`
		} `json:"interests"`
	} `json:"configuration"`
	Rules []struct {
		ID   ID     `json:"id"`
		Text string `json:"text"`
	} `json:"rules"`
	// v1 fallbacks
	URLsV1 struct {
		StreamingAPI string `json:"streaming_api"`
	} `json:"urls"`
	MaxTootChars int `json:"max_toot_chars"`
}

// AdminAccount is /api/v1/admin/accounts/:id.
type AdminAccount struct {
	ID        ID        `json:"id"`
	Username  string    `json:"username"`
	Domain    string    `json:"domain"`
	CreatedAt time.Time `json:"created_at"`
	Email     string    `json:"email"`
	Role      *struct {
		Name string `json:"name"`
	} `json:"role"`
	Confirmed  bool    `json:"confirmed"`
	Approved   bool    `json:"approved"`
	Disabled   bool    `json:"disabled"`
	Silenced   bool    `json:"silenced"`
	Suspended  bool    `json:"suspended"`
	Sensitized bool    `json:"sensitized"`
	Account    Account `json:"account"`
}

// AdminReport is /api/v1/admin/reports/:id.
type AdminReport struct {
	ID              ID            `json:"id"`
	ActionTaken     bool          `json:"action_taken"`
	Category        string        `json:"category"`
	Comment         string        `json:"comment"`
	Forwarded       bool          `json:"forwarded"`
	CreatedAt       time.Time     `json:"created_at"`
	Account         AdminAccount  `json:"account"`
	TargetAccount   AdminAccount  `json:"target_account"`
	AssignedAccount *AdminAccount `json:"assigned_account"`
	Statuses        []Status      `json:"statuses"`
}
