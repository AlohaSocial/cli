// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/render"
	"github.com/alohasocial/cli/internal/store"
)

type focusArea int

const (
	focusSidebar focusArea = iota
	focusMain
	focusThread
)

type mode int

const (
	modeNormal mode = iota
	modeHelp
	modeCompose
	modePrompt
	modeOutput
	modeAccounts
)

// Widths at which the layout changes.
const (
	wideWidth   = 140 // sidebar + timeline + thread
	mediumWidth = 100 // sidebar + timeline; a thread replaces the timeline
	sidebarW    = 24
)

// listView is a scrollable list of entries: a place, a thread or search results.
type listView struct {
	id       int
	title    string
	place    *Place
	entries  []entry
	cursor   int
	offset   int
	next     string
	loading  bool
	loaded   bool
	err      string
	pending  []entry
	isThread bool
}

func (v *listView) selected() *entry {
	if v == nil || v.cursor < 0 || v.cursor >= len(v.entries) {
		return nil
	}
	return &v.entries[v.cursor]
}

type switchedMsg struct {
	c    *api.Client
	acct *store.Account
	err  error
}

// Model is the Bubble Tea model of `aloha tui`.
type Model struct {
	opts   Options
	client *api.Client
	acct   *store.Account
	ctx    context.Context
	cancel context.CancelFunc
	live   Live

	theme  *render.Theme
	width  int
	height int

	places   []Place
	placeIdx int
	sideSel  int

	stack      []*listView
	thread     *listView
	placeViews map[string]*listView
	focus      focusArea
	mode       mode

	unread   int
	expanded map[api.ID]bool
	// visibility is the viewer's default audience, "" while unknown.
	visibility string
	cache      map[string][]string
	cacheW     int

	composer    *composer
	prompt      textinput.Model
	promptKind  string
	output      []string
	outputTitle string
	outputOff   int
	accSel      int

	toast    string
	toastErr bool
	toastSeq int
	liveGen  int
	seq      int

	hits layout
}

// layout remembers where things were drawn, for mouse clicks.
type layout struct {
	sideW, mainX0, threadX0 int
	side                    map[int]int // y → place index
	main, thread            map[int]int // y → entry index
}

// New builds the model. Call Run to start it on the terminal.
func New(o Options) *Model {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Model{
		opts:       o,
		client:     o.Client,
		acct:       o.Account,
		ctx:        ctx,
		cancel:     cancel,
		live:       o.Live,
		placeViews: map[string]*listView{},
		expanded:   map[api.ID]bool{},
		cache:      map[string][]string{},
		focus:      focusMain,
		width:      100,
		height:     30,
	}
	if m.live == nil {
		m.live = PollLive{Interval: time.Minute}
	}
	if m.opts.UnreadEvery <= 0 {
		m.opts.UnreadEvery = time.Minute
	}
	m.theme = render.NewTheme(&strings.Builder{}, true, o.Plain, 80)
	m.prompt = textinput.New()
	m.places = basePlaces(m.acct)
	m.openPlace(0)
	return m
}

// SetColor sets the colour profile and background for drawing; Run calls it
// with what the terminal reports.
func (m *Model) SetColor(p termenv.Profile, dark bool) {
	if m.opts.Plain {
		p = termenv.Ascii
	}
	m.theme.R.SetColorProfile(p)
	m.theme.R.SetHasDarkBackground(dark)
	m.theme.Color = p != termenv.Ascii
}

// Run starts the TUI and blocks until it quits.
func Run(ctx context.Context, o Options) error {
	m := New(o)
	m.SetColor(lipgloss.ColorProfile(), lipgloss.HasDarkBackground())
	popts := []tea.ProgramOption{tea.WithAltScreen(), tea.WithContext(ctx)}
	if o.Mouse {
		popts = append(popts, tea.WithMouseCellMotion())
	}
	_, err := tea.NewProgram(m, popts...).Run()
	m.cancel()
	if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
		return nil
	}
	return err
}

func (m *Model) nextID() int {
	m.seq++
	return m.seq
}

func (m *Model) current() *listView {
	if m.focus == focusThread && m.thread != nil {
		return m.thread
	}
	return m.stack[len(m.stack)-1]
}

func (m *Model) placeView() *listView { return m.stack[0] }

func (m *Model) wide() bool   { return m.width >= wideWidth }
func (m *Model) medium() bool { return m.width >= mediumWidth }

// openPlace switches the main view to place i. It returns the load command.
func (m *Model) openPlace(i int) tea.Cmd {
	if i < 0 || i >= len(m.places) {
		return nil
	}
	m.placeIdx, m.sideSel = i, i
	p := m.places[i]
	v, ok := m.placeViews[p.Key()]
	var cmds []tea.Cmd
	if !ok {
		v = &listView{id: m.nextID(), title: p.Title, place: &m.places[i], loading: true}
		m.placeViews[p.Key()] = v
		cmds = append(cmds, loadPlace(m.client, v.id, p, ""))
	} else if p.Kind != PlaceFeed {
		// Activities, messages, discover and moderation are cheap to refresh.
		v.loading = true
		cmds = append(cmds, loadPlace(m.client, v.id, p, ""))
	}
	m.stack = []*listView{v}
	m.thread = nil
	if m.focus == focusThread {
		m.focus = focusMain
	}
	if p.Kind == PlaceActivities {
		m.unread = 0
	}
	cmds = append(cmds, m.startLive())
	return tea.Batch(cmds...)
}

// pushView puts a temporary view (tag feed, profile, search, narrow thread) on the stack.
func (m *Model) pushView(title string, p *Place, isThread bool) *listView {
	v := &listView{id: m.nextID(), title: title, place: p, loading: true, isThread: isThread}
	m.stack = append(m.stack, v)
	m.focus = focusMain
	return v
}

func (m *Model) newestStatusID(v *listView) string {
	for _, list := range [][]entry{v.pending, v.entries} {
		for _, e := range list {
			if e.status != nil {
				return string(e.status.ID)
			}
		}
	}
	return ""
}

// startLive (re)starts the live source for the open place.
func (m *Model) startLive() tea.Cmd {
	m.liveGen++
	v := m.placeView()
	if v.place == nil || !v.place.Live() || m.live == nil {
		return nil
	}
	gen := m.liveGen
	inner := m.live.Watch(m.ctx, m.client, *v.place, m.newestStatusID(v))
	if inner == nil {
		return nil
	}
	return func() tea.Msg {
		msg := inner()
		if lm, ok := msg.(LiveMsg); ok {
			lm.gen = gen
			return lm
		}
		return msg
	}
}

func unreadTick(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg { return unreadTickMsg{} })
}

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd {
	v := m.placeView()
	return tea.Batch(
		loadPlace(m.client, v.id, *v.place, ""),
		loadExtras(m.client, m.acct != nil && hasAdminScope(m.acct.Scopes)),
		loadUnread(m.client),
		unreadTick(m.opts.UnreadEvery),
		m.startLive(),
	)
}

func (m *Model) setToast(text string, isErr bool) tea.Cmd {
	m.toast, m.toastErr = text, isErr
	m.toastSeq++
	seq := m.toastSeq
	return tea.Tick(4*time.Second, func(time.Time) tea.Msg { return clearToastMsg{seq: seq} })
}

func errText(err error) string {
	var ae *api.Error
	if errors.As(err, &ae) && ae.Status == 401 {
		return "the sign-in has ended: run `aloha login` again"
	}
	return render.CleanLine(err.Error())
}

func (m *Model) findView(id int) *listView {
	if m.thread != nil && m.thread.id == id {
		return m.thread
	}
	for _, v := range m.stack {
		if v.id == id {
			return v
		}
	}
	for _, v := range m.placeViews {
		if v.id == id {
			return v
		}
	}
	return nil
}

// eachStatus calls f with every post pointer held in any view.
func (m *Model) eachStatus(f func(**api.Status)) {
	seen := map[*listView]bool{}
	visit := func(v *listView) {
		if v == nil || seen[v] {
			return
		}
		seen[v] = true
		for _, list := range [][]entry{v.entries, v.pending} {
			for i := range list {
				e := &list[i]
				switch {
				case e.status != nil:
					f(&e.status)
				case e.notif != nil && e.notif.Status != nil:
					f(&e.notif.Status)
				case e.conv != nil && e.conv.LastStatus != nil:
					f(&e.conv.LastStatus)
				}
			}
		}
	}
	for _, v := range m.stack {
		visit(v)
	}
	visit(m.thread)
	for _, v := range m.placeViews {
		visit(v)
	}
}

// replaceStatus puts an updated post wherever it is shown.
func (m *Model) replaceStatus(st *api.Status) {
	m.eachStatus(func(p **api.Status) {
		s := *p
		switch {
		case s.ID == st.ID:
			cp := *st
			*p = &cp
		case s.Reblog != nil && s.Reblog.ID == st.ID:
			cp := *st
			s.Reblog = &cp
		}
	})
	m.cache = map[string][]string{}
}

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.cache = map[string][]string{}
		if m.composer != nil {
			w, h := m.overlaySize()
			m.composer.setSize(w, h)
		}
		if !m.wide() && m.thread != nil {
			// a thread pane no longer fits: show it in the timeline's place
			t := m.thread
			m.thread = nil
			m.stack = append(m.stack, t)
			m.focus = focusMain
		}
		return m, nil
	case tea.KeyMsg:
		return m, m.handleKey(msg)
	case tea.MouseMsg:
		return m, m.handleMouse(msg)
	case loadedMsg:
		v := m.findView(msg.viewID)
		if v == nil {
			return m, nil
		}
		v.loading = false
		v.loaded = true
		if msg.err != nil {
			v.err = errText(msg.err)
			return m, nil
		}
		v.err = ""
		if msg.appendTo {
			v.entries = append(v.entries, dedupe(v.entries, msg.entries)...)
		} else {
			v.entries = msg.entries
			v.pending = nil
			if v.cursor >= len(v.entries) {
				v.cursor = 0
				v.offset = 0
			}
			if v.isThread {
				for i, e := range v.entries {
					if e.focus {
						v.cursor = i
						v.offset = i
					}
				}
			}
		}
		v.next = msg.next
		m.cache = map[string][]string{}
		if v.place != nil && v.place.Kind == PlaceActivities && !msg.appendTo && len(v.entries) > 0 && v.entries[0].notif != nil {
			m.unread = 0
			return m, markActivitiesRead(m.client, string(v.entries[0].notif.ID))
		}
		if v == m.placeView() && !msg.appendTo {
			return m, m.startLive()
		}
		return m, nil
	case LiveMsg:
		if msg.gen != m.liveGen {
			return m, nil
		}
		v := m.placeView()
		if msg.Err == nil && len(msg.Statuses) > 0 && v.place != nil && msg.PlaceKey == v.place.Key() {
			var fresh []entry
			for i := range msg.Statuses {
				fresh = append(fresh, entry{status: &msg.Statuses[i], filter: v.place.FilterContext()})
			}
			fresh = dedupe(append(append([]entry{}, v.pending...), v.entries...), fresh)
			v.pending = append(fresh, v.pending...)
		}
		return m, m.startLive()
	case extrasMsg:
		m.visibility = msg.visibility
		if c := m.composer; c != nil && c.replyTo != "" && !c.audienceSet {
			c.visibility = api.StricterVisibility(c.visibility, m.visibility)
		}
		var extra []Place
		for _, l := range msg.lists {
			extra = append(extra, listPlace(l))
		}
		for _, t := range msg.tags {
			extra = append(extra, tagPlace(t.Name))
		}
		if msg.moderation {
			extra = append(extra, moderationPlace())
		}
		cur := m.places[m.placeIdx].Key()
		m.places = append(basePlaces(m.acct), extra...)
		// the views point into m.places: re-point them
		for i := range m.places {
			if v, ok := m.placeViews[m.places[i].Key()]; ok {
				v.place = &m.places[i]
			}
			if m.places[i].Key() == cur {
				m.placeIdx = i
			}
		}
		return m, nil
	case unreadMsg:
		if msg.err == nil && !(m.places[m.placeIdx].Kind == PlaceActivities) {
			m.unread = msg.count
		}
		return m, nil
	case unreadTickMsg:
		return m, tea.Batch(loadUnread(m.client), unreadTick(m.opts.UnreadEvery))
	case statusMsg:
		if msg.err != nil {
			return m, m.setToast(errText(msg.err), true)
		}
		m.replaceStatus(msg.st)
		return m, m.setToast(msg.toast, false)
	case reportMsg:
		if msg.err != nil {
			return m, m.setToast(errText(msg.err), true)
		}
		for _, v := range m.allViews() {
			for i := range v.entries {
				if v.entries[i].report != nil && v.entries[i].report.ID == msg.r.ID {
					r := *msg.r
					v.entries[i].report = &r
				}
			}
		}
		m.cache = map[string][]string{}
		return m, m.setToast(msg.toast, false)
	case toastMsg:
		if msg.err != nil {
			return m, m.setToast(errText(msg.err), true)
		}
		return m, m.setToast(msg.text, false)
	case clearToastMsg:
		if msg.seq == m.toastSeq {
			m.toast = ""
		}
		return m, nil
	case outputMsg:
		m.mode = modeOutput
		m.outputTitle = msg.title
		text := strings.TrimRight(msg.text, "\n")
		if msg.err != nil && text == "" {
			text = msg.err.Error()
		}
		m.output = strings.Split(render.Clean(text), "\n")
		m.outputOff = 0
		return m, nil
	case sourceMsg:
		if msg.err != nil {
			return m, m.setToast(errText(msg.err), true)
		}
		c := m.newComposer()
		c.editID = msg.id
		c.context = "Editing your post"
		c.text.SetValue(msg.text)
		if msg.cw != "" {
			c.showCW = true
			c.cw.SetValue(msg.cw)
		}
		c.markClean()
		m.composer = c
		m.mode = modeCompose
		return m, nil
	case editorDoneMsg:
		if m.composer == nil {
			return m, nil
		}
		if msg.err != nil {
			m.composer.err = "editor: " + msg.err.Error()
			return m, nil
		}
		m.composer.text.SetValue(msg.text)
		return m, nil
	case draftsSyncedMsg:
		if msg.err != nil {
			return m, m.setToast("The drafts are not synced: "+errText(msg.err)+". They are safe on this machine.", true)
		}
		return m, nil
	case postedMsg:
		if m.composer != nil {
			m.composer.sending = false
		}
		if msg.err != nil {
			if m.composer != nil {
				m.composer.err = errText(msg.err)
			}
			return m, nil
		}
		edited := m.composer != nil && m.composer.editID != ""
		m.composer = nil
		m.mode = modeNormal
		var cmds []tea.Cmd
		if msg.st != nil {
			if edited {
				m.replaceStatus(msg.st)
				cmds = append(cmds, m.setToast("Updated.", false))
			} else {
				cmds = append(cmds, m.setToast("Posted.", false))
				if pv := m.placeView(); pv.place != nil && pv.place.Path == "/api/v1/timelines/home" && len(pv.place.Query) == 0 {
					st := *msg.st
					pv.entries = append([]entry{{status: &st}}, pv.entries...)
					m.cache = map[string][]string{}
				}
			}
		} else {
			cmds = append(cmds, m.setToast("Scheduled.", false))
		}
		if t := m.threadView(); t != nil && len(t.entries) > 0 {
			for _, e := range t.entries {
				if e.focus && e.status != nil {
					t.loading = true
					cmds = append(cmds, loadThread(m.client, t.id, string(e.status.Shown().ID)))
				}
			}
		}
		return m, tea.Batch(cmds...)
	case switchedMsg:
		if msg.err != nil {
			return m, m.setToast(errText(msg.err), true)
		}
		m.cancel()
		m.ctx, m.cancel = context.WithCancel(context.Background())
		m.client, m.acct = msg.c, msg.acct
		m.places = basePlaces(m.acct)
		m.placeViews = map[string]*listView{}
		m.cache = map[string][]string{}
		m.unread = 0
		m.visibility = ""
		m.mode = modeNormal
		m.openPlace(0)
		return m, tea.Batch(m.Init(), m.setToast("Now using "+m.acct.Name, false))
	}
	if m.mode == modeCompose && m.composer != nil {
		cmd, _, _, _ := m.composer.update(msg)
		return m, cmd
	}
	if m.mode == modePrompt {
		var cmd tea.Cmd
		m.prompt, cmd = m.prompt.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *Model) allViews() []*listView {
	out := append([]*listView{}, m.stack...)
	if m.thread != nil {
		out = append(out, m.thread)
	}
	for _, v := range m.placeViews {
		out = append(out, v)
	}
	return out
}

// threadView is the open thread, in the side pane or on the stack.
func (m *Model) threadView() *listView {
	if m.thread != nil {
		return m.thread
	}
	if top := m.stack[len(m.stack)-1]; top.isThread {
		return top
	}
	return nil
}

func dedupe(have, add []entry) []entry {
	seen := map[string]bool{}
	for _, e := range have {
		seen[e.key()] = true
	}
	var out []entry
	for _, e := range add {
		if !seen[e.key()] {
			seen[e.key()] = true
			out = append(out, e)
		}
	}
	return out
}

func (m *Model) newComposer() *composer {
	max := 500
	if m.acct != nil && m.acct.Info.MaxCharacters > 0 {
		max = m.acct.Info.MaxCharacters
	}
	c := newComposer(max)
	w, h := m.overlaySize()
	c.setSize(w, h)
	return c
}

func (m *Model) overlaySize() (int, int) {
	w := m.width
	if m.medium() {
		w -= sidebarW + 1
	}
	return w - 2, m.height - 2
}

func (m *Model) ownPost(st *api.Status) bool {
	return m.acct != nil && st != nil && string(st.Account.ID) == m.acct.UserID
}

func mentionPrefix(st *api.Status, self string) string {
	seen := map[string]bool{strings.ToLower(self): true}
	var out []string
	add := func(acct string) {
		if acct != "" && !seen[strings.ToLower(acct)] {
			seen[strings.ToLower(acct)] = true
			out = append(out, "@"+acct)
		}
	}
	add(st.Account.Acct)
	for _, mm := range st.Mentions {
		add(mm.Acct)
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, " ") + " "
}

func excerpt(st *api.Status, n int) string {
	t := strings.Join(strings.Fields(render.HTMLToText(st.Content, false).Body), " ")
	if r := []rune(t); len(r) > n {
		t = string(r[:n-1]) + "…"
	}
	return t
}

func (m *Model) startCompose(kind string, st *api.Status) {
	c := m.newComposer()
	switch kind {
	case "reply":
		sh := st.Shown()
		self := ""
		if m.acct != nil {
			self = m.acct.Acct
		}
		c.replyTo = string(sh.ID)
		c.visibility = api.StricterVisibility(sh.Visibility, m.visibility)
		if sh.SpoilerText != "" {
			c.showCW = true
			c.cw.SetValue(sh.SpoilerText)
		}
		c.text.SetValue(mentionPrefix(sh, self))
		c.context = fmt.Sprintf("Replying to %s: %s", render.CleanLine(sh.Account.Name()), excerpt(sh, 80))
	case "quote":
		sh := st.Shown()
		c.quote = string(sh.ID)
		c.context = fmt.Sprintf("Quoting %s: %s", render.CleanLine(sh.Account.Name()), excerpt(sh, 80))
	}
	c.canKeep = m.opts.SaveDraft != nil && m.acct != nil
	c.markClean()
	m.composer = c
	m.mode = modeCompose
}

// keepDraft closes the composer and keeps what is in it as a draft. The draft
// is on the disk before the composer goes; the other devices get it afterwards.
func (m *Model) keepDraft() tea.Cmd {
	c := m.composer
	if c.sending {
		return nil
	}
	if strings.TrimSpace(c.text.Value()) == "" && len(c.media) == 0 {
		c.err = "there is nothing to keep"
		return nil
	}
	name, err := m.opts.SaveDraft(m.acct, c.request())
	if err != nil {
		c.err = "could not be kept as a draft: " + errText(err)
		return nil
	}
	m.composer = nil
	m.mode = modeNormal
	toast := m.setToast("Kept as draft "+name+". See :drafts", false)
	if m.opts.SyncDrafts == nil {
		return toast
	}
	run, ctx, client, acct := m.opts.SyncDrafts, m.ctx, m.client, m.acct
	return tea.Batch(toast, func() tea.Msg { return draftsSyncedMsg{err: run(ctx, client, acct)} })
}

func (m *Model) send() tea.Cmd {
	c := m.composer
	if c == nil || c.sending {
		return nil
	}
	if strings.TrimSpace(c.text.Value()) == "" && len(c.media) == 0 {
		c.err = "the post is empty"
		return nil
	}
	if c.length() > c.max {
		c.err = fmt.Sprintf("too long: this server takes %d characters", c.max)
		return nil
	}
	c.sending = true
	c.err = ""
	if c.editID != "" {
		cw := ""
		if c.showCW {
			cw = c.cw.Value()
		}
		return editStatus(m.client, c.editID, c.text.Value(), cw, m.acct != nil && m.acct.Info.IsAloha)
	}
	req := c.request()
	client := m.client
	post := m.opts.Post
	ctx := m.ctx
	return func() tea.Msg {
		if post == nil {
			return postedMsg{err: errors.New("posting is not available")}
		}
		// no time limit: an upload that stands still ends by itself
		st, err := post(ctx, client, req)
		return postedMsg{st: st, err: err}
	}
}
