// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package render

import (
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

// Link is a link found in a post, shown as a footnote.
type Link struct {
	Text string
	URL  string
	// Mismatch is set when the visible text looks like an address on a
	// different host than the one the link goes to.
	Mismatch bool
}

// Text is a post's content as plain text, with its links.
type Text struct {
	Body  string
	Links []Link
}

// HTMLToText converts Mastodon post HTML to plain text. Paragraphs become
// blank-line separated, <br> a newline; mentions and hashtags keep their
// visible text; other links are kept as their text and listed as footnotes
// (numbered [1], [2] … in the text when footnotes is true).
func HTMLToText(src string, footnotes bool) Text {
	var out Text
	if !strings.ContainsAny(src, "<&") {
		out.Body = strings.TrimSpace(Clean(src))
		return out
	}
	doc, err := html.Parse(strings.NewReader("<div>" + src + "</div>"))
	if err != nil {
		out.Body = Clean(src)
		return out
	}
	b := &strings.Builder{}
	var walk func(n *html.Node)
	newline := func(count int) {
		s := b.String()
		have := len(s) - len(strings.TrimRight(s, "\n"))
		if len(strings.TrimSpace(s)) == 0 {
			return
		}
		for i := have; i < count; i++ {
			b.WriteByte('\n')
		}
	}
	walk = func(n *html.Node) {
		switch n.Type {
		case html.TextNode:
			b.WriteString(n.Data)
			return
		case html.ElementNode:
			switch n.Data {
			case "br":
				b.WriteByte('\n')
				return
			case "p", "div", "blockquote", "pre", "ul", "ol":
				newline(2)
				if n.Data == "blockquote" {
					saved := b
					b = &strings.Builder{}
					for c := n.FirstChild; c != nil; c = c.NextSibling {
						walk(c)
					}
					quoted := strings.TrimSpace(b.String())
					b = saved
					for i, line := range strings.Split(quoted, "\n") {
						if i > 0 {
							b.WriteByte('\n')
						}
						b.WriteString("│ " + line)
					}
					newline(2)
					return
				}
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					walk(c)
				}
				newline(2)
				return
			case "li":
				newline(1)
				b.WriteString("• ")
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					walk(c)
				}
				newline(1)
				return
			case "span":
				if hasClass(n, "invisible") {
					return
				}
				if hasClass(n, "ellipsis") {
					for c := n.FirstChild; c != nil; c = c.NextSibling {
						walk(c)
					}
					b.WriteString("…")
					return
				}
			case "a":
				href := attr(n, "href")
				saved := b
				b = &strings.Builder{}
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					walk(c)
				}
				text := b.String()
				b = saved
				b.WriteString(text)
				if href == "" || hasClass(n, "mention") || hasClass(n, "hashtag") ||
					strings.HasPrefix(text, "@") || strings.HasPrefix(text, "#") {
					return
				}
				l := Link{Text: strings.TrimSpace(text), URL: href}
				l.Mismatch = looksLikeOtherHost(l.Text, href)
				out.Links = append(out.Links, l)
				if footnotes {
					b.WriteString("[" + itoa(len(out.Links)) + "]")
				}
				return
			case "script", "style":
				return
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	out.Body = strings.TrimSpace(Clean(b.String()))
	for i := range out.Links {
		out.Links[i].Text = CleanLine(out.Links[i].Text)
		out.Links[i].URL = CleanLine(out.Links[i].URL)
	}
	return out
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, class string) bool {
	for _, c := range strings.Fields(attr(n, "class")) {
		if c == class || c == "u-url" && class == "mention" && strings.Contains(attr(n, "class"), "mention") {
			return true
		}
	}
	return false
}

// looksLikeOtherHost is the link-safety rule: visible text that names an
// address on host A while the link goes to host B.
func looksLikeOtherHost(text, href string) bool {
	t := strings.TrimSpace(strings.TrimSuffix(text, "…"))
	if !strings.Contains(t, ".") || strings.ContainsAny(t, " \n") {
		return false
	}
	if !strings.Contains(t, "://") {
		t = "https://" + t
	}
	tu, err1 := url.Parse(t)
	hu, err2 := url.Parse(href)
	if err1 != nil || err2 != nil || tu.Host == "" || hu.Host == "" {
		return false
	}
	th := strings.TrimPrefix(strings.ToLower(tu.Hostname()), "www.")
	hh := strings.TrimPrefix(strings.ToLower(hu.Hostname()), "www.")
	return th != hh
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + string(rune('0'+n%10))
}

// Host is the host of a URL, for showing where a link really goes.
func Host(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}
