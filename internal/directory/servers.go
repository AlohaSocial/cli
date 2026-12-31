// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package directory

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/alohasocial/cli/internal/render"
)

// Server is one entry. The fields are named as in the published list, except
// for the last three, which are worked out here. Every text in it is one
// written by a stranger, already free of control characters and cut to a
// sensible length; every address is https.
type Server struct {
	Domain          string   `json:"domain"`
	Name            string   `json:"name"`
	Description     string   `json:"description"`
	LongDescription string   `json:"long_description,omitempty"`
	Languages       []string `json:"languages"`
	Region          Region   `json:"region"`
	Operator        Operator `json:"operator"`
	Signup          Signup   `json:"signup"`
	MinAge          int      `json:"min_age,omitempty"`
	TermsURL        string   `json:"terms_url,omitempty"`
	PrivacyURL      string   `json:"privacy_url,omitempty"`
	Rules           []string `json:"rules,omitempty"`
	State           string   `json:"state"`

	// Bluesky says whether the server supports Bluesky.
	Bluesky bool `json:"bluesky"`
	// Joinable says whether the server takes new accounts, as far as the list knows.
	Joinable bool `json:"joinable"`
	// Suggested marks the first server of a selection that can be joined.
	Suggested bool `json:"suggested"`

	score float64
}

// Region says where a server is.
type Region struct {
	Hosting string `json:"hosting,omitempty"`
}

// Operator is who runs a server.
type Operator struct {
	Name    string `json:"name,omitempty"`
	Website string `json:"website,omitempty"`
}

// Signup is how to get an account.
type Signup struct {
	Mode         string `json:"mode"`                    // open or approval
	State        string `json:"state"`                   // open, closed or unavailable
	Capacity     string `json:"capacity"`                // plenty, some, few or full
	ApprovalWait string `json:"approval_wait,omitempty"` // none, short or long
}

var (
	languageTag = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{1,8}){0,3}$`)
	countryCode = regexp.MustCompile(`^[A-Z]{2}$`)
	word        = regexp.MustCompile(`^[a-z_]{1,20}$`)
)

// parse reads the entries of a verified payload. An entry without a usable
// host name is left out; a field that is not what it should be is ignored.
func parse(payload []byte) ([]Server, error) {
	var p struct {
		Entries []json.RawMessage `json:"entries"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	servers := []Server{}
	seen := map[string]bool{}
	for _, raw := range p.Entries {
		var e struct {
			Server
			Atproto struct {
				Enabled bool `json:"enabled"`
			} `json:"atproto"`
			Weight  *float64 `json:"weight"`
			Balance *float64 `json:"balance"`
		}
		var wrongType *json.UnmarshalTypeError
		if err := json.Unmarshal(raw, &e); err != nil && !errors.As(err, &wrongType) {
			continue
		}
		s := e.Server
		host, ok := hostName(s.Domain)
		if !ok || seen[host] {
			continue
		}
		seen[host] = true
		s.Domain = host
		if s.Name = line(s.Name, 80); s.Name == "" {
			s.Name = host
		}
		s.Description = line(s.Description, 500)
		s.LongDescription = text(s.LongDescription, 5000)
		s.Operator = Operator{Name: line(s.Operator.Name, 120), Website: httpsURL(s.Operator.Website)}
		s.TermsURL, s.PrivacyURL = httpsURL(s.TermsURL), httpsURL(s.PrivacyURL)
		s.Languages = slices.DeleteFunc(firstN(s.Languages, 20), func(l string) bool { return !languageTag.MatchString(l) })
		if s.Languages == nil {
			s.Languages = []string{}
		}
		if !countryCode.MatchString(s.Region.Hosting) {
			s.Region.Hosting = ""
		}
		for _, w := range []*string{&s.State, &s.Signup.Mode, &s.Signup.State, &s.Signup.Capacity, &s.Signup.ApprovalWait} {
			if !word.MatchString(*w) {
				*w = ""
			}
		}
		s.Rules = firstN(s.Rules, 50)
		for i, r := range s.Rules {
			s.Rules[i] = line(r, 300)
		}
		if s.MinAge < 0 || s.MinAge > 150 {
			s.MinAge = 0
		}
		s.Bluesky = e.Atproto.Enabled
		s.Joinable = s.Signup.State == "open" && s.Signup.Capacity != "full"
		s.Suggested = false
		s.score = within(e.Weight, 0.5, 2) * within(e.Balance, 0.25, 1)
		servers = append(servers, s)
	}
	return servers, nil
}

// within is the number between lo and hi, 1 when there is none.
func within(f *float64, lo, hi float64) float64 {
	if f == nil {
		return 1
	}
	return min(max(*f, lo), hi)
}

// Choice narrows and orders the list.
type Choice struct {
	// Prefer is the language of the person; servers that share it come first.
	Prefer string
	// Language keeps only the servers with this language.
	Language string
	// Bluesky keeps only the servers that support Bluesky.
	Bluesky bool
}

// Choose returns the servers of a choice: those that can be joined now first,
// then those sharing the language, then the featured ones, then by the
// directory's weight and balance, then by name. The first that can be joined
// is marked as suggested.
func Choose(servers []Server, c Choice) []Server {
	out := []Server{}
	for _, s := range servers {
		if c.Bluesky && !s.Bluesky || c.Language != "" && !s.Speaks(c.Language) {
			continue
		}
		s.Suggested = false
		out = append(out, s)
	}
	first := func(a, b bool) int {
		switch {
		case a == b:
			return 0
		case a:
			return -1
		}
		return 1
	}
	slices.SortStableFunc(out, func(a, b Server) int {
		return cmp.Or(
			first(a.Joinable, b.Joinable),
			first(a.Speaks(c.Prefer), b.Speaks(c.Prefer)),
			first(a.State == "featured", b.State == "featured"),
			cmp.Compare(b.score, a.score),
			strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)),
			strings.Compare(a.Domain, b.Domain),
		)
	})
	if len(out) > 0 && out[0].Joinable {
		out[0].Suggested = true
	}
	return out
}

// Speaks says whether the server names a language. Regions do not count: "de"
// finds "de-AT", and "de-CH" finds "de".
func (s *Server) Speaks(tag string) bool {
	return slices.ContainsFunc(s.Languages, func(l string) bool { return baseLanguage(l) == baseLanguage(tag) })
}

func baseLanguage(tag string) string {
	base, _, _ := strings.Cut(strings.ToLower(tag), "-")
	return base
}

// IsLanguage says whether tag has the form of a language code.
func IsLanguage(tag string) bool { return languageTag.MatchString(tag) }

// hostName reads a plain host name: letters, digits and hyphens in at least two
// parts. No port, no address in numbers, no other script than ASCII.
func hostName(s string) (string, bool) {
	s = strings.ToLower(s)
	labels := strings.Split(s, ".")
	if len(s) > 253 || len(labels) < 2 {
		return "", false
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return "", false
		}
		for _, r := range l {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
				return "", false
			}
		}
	}
	if last := labels[len(labels)-1]; last[0] >= '0' && last[0] <= '9' {
		return "", false
	}
	return s, true
}

// httpsURL is s when it is an https address on a plain host name, else "".
func httpsURL(s string) string {
	if len(s) > 2000 {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return ""
	}
	if _, ok := hostName(u.Hostname()); !ok {
		return ""
	}
	return render.CleanLine(u.String())
}

func line(s string, limit int) string { return shorten(render.CleanLine(s), limit) }

func text(s string, limit int) string { return shorten(strings.TrimSpace(render.Clean(s)), limit) }

func shorten(s string, limit int) string {
	if r := []rune(s); len(r) > limit {
		return strings.TrimSpace(string(r[:limit-1])) + "…"
	}
	return s
}

func firstN[T any](s []T, n int) []T {
	if len(s) > n {
		return s[:n]
	}
	return s
}
