package main

import (
	"net/url"
	"strings"
	"unicode/utf8"
)

const (
	maxInMemoryHistory = 200
	maxTabTitleRunes   = 28
	defaultTabTitle    = "Nova tab"
)

// Tab holds the lightweight in-memory state for a single browser tab.
// In Light mode all tabs share one WebView and restore ScrollY on switch.
// In Real mode each tab owns a live WebKitWebView widget in a GtkStack.
type Tab struct {
	ID           int
	Title        string
	URL          string
	History      []string
	HistoryIndex int
	ScrollY      int
	simple       *SimpleHistory
}

// TabSummary is the compact tab projection sent to the toolbar UI.
type TabSummary struct {
	ID     int    `json:"id"`
	Title  string `json:"title"`
	URL    string `json:"url"`
	Active bool   `json:"active"`
}

// TabManager manages an ordered in-memory list of tabs for the active window.
// Callers are responsible for synchronization.
type TabManager struct {
	tabs   []*Tab
	active int
	nextID int
}

// NewTabManager creates an empty TabManager.
func NewTabManager() *TabManager {
	return &TabManager{
		active: -1,
		nextID: 1,
	}
}

// Active returns the currently selected tab, or nil if none exist.
func (m *TabManager) Active() *Tab {
	if m.active < 0 || m.active >= len(m.tabs) {
		return nil
	}
	return m.tabs[m.active]
}

// ByID returns the tab with the given ID, or nil if not found.
func (m *TabManager) ByID(id int) *Tab {
	idx := m.indexOf(id)
	if idx < 0 {
		return nil
	}
	return m.tabs[idx]
}

// Create appends a new tab pointing to initialURL and makes it active.
func (m *TabManager) Create(initialURL string) *Tab {
	id := m.nextID
	m.nextID++

	tab := &Tab{
		ID:           id,
		Title:        shortTabTitle("", initialURL),
		URL:          initialURL,
		History:      []string{initialURL},
		HistoryIndex: 0,
		ScrollY:      0,
		simple:       newSimpleHistory(initialURL),
	}
	m.tabs = append(m.tabs, tab)
	m.active = len(m.tabs) - 1
	return tab
}

// Switch selects the tab with the given ID.
func (m *TabManager) Switch(id int) (*Tab, bool) {
	idx := m.indexOf(id)
	if idx < 0 {
		return nil, false
	}
	m.active = idx
	return m.tabs[idx], true
}

// SwitchNext selects the next tab, wrapping around to the first tab.
func (m *TabManager) SwitchNext() (*Tab, bool) {
	if len(m.tabs) == 0 {
		return nil, false
	}
	m.active = (m.active + 1) % len(m.tabs)
	return m.tabs[m.active], true
}

// SwitchPrev selects the previous tab, wrapping around to the last tab.
func (m *TabManager) SwitchPrev() (*Tab, bool) {
	if len(m.tabs) == 0 {
		return nil, false
	}
	m.active = (m.active - 1 + len(m.tabs)) % len(m.tabs)
	return m.tabs[m.active], true
}

// Close removes the tab with the given ID. If it was the last open tab, it is
// replaced with a fresh tab at fallbackURL so the window is never tabless.
func (m *TabManager) Close(id int, fallbackURL string) (active *Tab, replaced bool, ok bool) {
	if len(m.tabs) == 0 {
		return m.Create(fallbackURL), true, true
	}

	idx := m.indexOf(id)
	if idx < 0 {
		return nil, false, false
	}

	if len(m.tabs) == 1 {
		m.tabs = nil
		m.active = -1
		return m.Create(fallbackURL), true, true
	}

	m.tabs = append(m.tabs[:idx], m.tabs[idx+1:]...)
	if idx < m.active {
		m.active--
	} else if m.active >= len(m.tabs) {
		m.active = len(m.tabs) - 1
	}
	return m.tabs[m.active], false, true
}

// Summaries returns lightweight tab descriptors for rendering the tab strip.
func (m *TabManager) Summaries() []TabSummary {
	out := make([]TabSummary, len(m.tabs))
	for i, t := range m.tabs {
		title := t.Title
		if title == "" {
			title = shortTabTitle("", t.URL)
		}
		out[i] = TabSummary{
			ID:     t.ID,
			Title:  title,
			URL:    t.URL,
			Active: i == m.active,
		}
	}
	return out
}

// PushHistory appends target to the tab's in-memory history stack, replacing
// the active slot if it refers to the same page (e.g. trailing slash difference).
// Observed page transitions can later be marked as intermediate redirect hops.
func (t *Tab) PushHistory(target string) {
	t.pushHistory(target, false)
}

// PushUserHistory appends a deliberate navigation target. It is never marked
// as an intermediate redirect hop.
func (t *Tab) PushUserHistory(target string) {
	t.pushHistory(target, true)
}

func (t *Tab) pushHistory(target string, userNav bool) {
	h := t.ensureSimpleHistory()
	if t.HistoryIndex >= 0 && t.HistoryIndex < len(t.History) {
		if samePageURL(t.History[t.HistoryIndex], target) {
			t.History[t.HistoryIndex] = target
			t.URL = target
			h.observe(target, userNav, false)
			return
		}
		t.History = t.History[:t.HistoryIndex+1]
	} else {
		t.History = nil
	}

	t.History = append(t.History, target)
	if len(t.History) > maxInMemoryHistory {
		excess := len(t.History) - maxInMemoryHistory
		t.History = t.History[excess:]
	}
	t.HistoryIndex = len(t.History) - 1
	t.URL = target
	t.ScrollY = 0
	h.observe(target, userNav, false)
}

// ReplaceCurrent updates the tab's active history entry in place without
// dropping forward history.
func (t *Tab) ReplaceCurrent(target string) {
	h := t.ensureSimpleHistory()
	if t.HistoryIndex >= 0 && t.HistoryIndex < len(t.History) {
		t.History[t.HistoryIndex] = target
	} else {
		t.History = []string{target}
		t.HistoryIndex = 0
	}
	t.URL = target
	h.observe(target, false, true)
}

// SetScrollY stores the vertical scroll position (clamped to >= 0).
func (t *Tab) SetScrollY(y int) {
	if t == nil {
		return
	}
	if y < 0 {
		y = 0
	}
	t.ScrollY = y
}

// CanBack reports whether the tab has a previous non-redirect entry in memory.
func (t *Tab) CanBack() bool {
	if t == nil {
		return false
	}
	return t.ensureSimpleHistory().canBack()
}

// CanForward reports whether the tab has a next non-redirect entry in memory.
func (t *Tab) CanForward() bool {
	if t == nil {
		return false
	}
	return t.ensureSimpleHistory().canForward()
}

// SetTitle updates the tab's compact display title from a page title or URL.
func (t *Tab) SetTitle(pageTitle, pageURL string) {
	if t == nil {
		return
	}
	trimmed := strings.TrimSpace(pageTitle)
	if trimmed != "" {
		t.Title = truncateRunes(trimmed, maxTabTitleRunes)
		return
	}
	if t.Title == "" || !isBlankURL(pageURL) {
		t.Title = shortTabTitle("", pageURL)
	}
}

func (m *TabManager) indexOf(id int) int {
	for i, t := range m.tabs {
		if t.ID == id {
			return i
		}
	}
	return -1
}

func shortTabTitle(pageTitle, pageURL string) string {
	trimmed := strings.TrimSpace(pageTitle)
	if trimmed != "" {
		return truncateRunes(trimmed, maxTabTitleRunes)
	}
	if !isBlankURL(pageURL) {
		if parsed, err := url.Parse(strings.TrimSpace(pageURL)); err == nil && parsed.Host != "" {
			return truncateRunes(parsed.Host, maxTabTitleRunes)
		}
	}
	return defaultTabTitle
}

func truncateRunes(s string, max int) string {
	if max <= 1 || utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return strings.TrimSpace(string(runes[:max-1])) + "…"
}
