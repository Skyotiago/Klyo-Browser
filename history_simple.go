package main

import (
	"net/url"
	"strings"
	"time"
)

const (
	// historyFastTransition is the window below which an automatic page
	// change (301/302, meta refresh, JS replace) collapses onto the top of the
	// stack instead of pushing a new entry.
	historyFastTransition = 1500 * time.Millisecond
	// historyBackCooldown is the window after Back in which a bounce back to
	// the page we just left is ignored.
	historyBackCooldown = 2000 * time.Millisecond
)

// historyIgnoredQueryParams are query parameters added by sites after load
// (for example policies.google.com?client_theme=dark) that must not create a
// new history entry.
var historyIgnoredQueryParams = map[string]bool{
	"client_theme": true,
	"theme":        true,
	"dark":         true,
}

// normalizeHistoryURL returns raw without theme/dark query parameters so two
// URLs that differ only by those parameters compare as the same page.
func normalizeHistoryURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	if u.RawQuery != "" {
		q := u.Query()
		for key := range q {
			if historyIgnoredQueryParams[strings.ToLower(key)] {
				q.Del(key)
			}
		}
		// Always re-encode so parameter order is canonical for comparisons.
		u.RawQuery = q.Encode()
	}
	return u.String()
}

type simpleHistoryEntry struct {
	URL          string
	At           time.Time
	Intermediate bool
	Stable       bool // explicit navigation or target of Back/Forward: never marked intermediate
}

// SimpleHistory is a per-tab history stack that skips redirect hops.
// Entries reached quickly after the previous one (< 1200 ms) are marked as
// intermediate jumps and ignored by Back/Forward.
type SimpleHistory struct {
	entries      []simpleHistoryEntry
	index        int
	lastBackAt   time.Time
	lastBackFrom string
	now          func() time.Time
}

func newSimpleHistory(rootURL string) *SimpleHistory {
	h := &SimpleHistory{now: time.Now, index: 0}
	root := strings.TrimSpace(rootURL)
	if root != "" {
		h.entries = []simpleHistoryEntry{{URL: root, At: h.clock(), Stable: true}}
	}
	h.index = len(h.entries) - 1
	return h
}

func (h *SimpleHistory) clock() time.Time {
	if h != nil && h.now != nil {
		return h.now()
	}
	return time.Now()
}

func (h *SimpleHistory) clampIndex() {
	if len(h.entries) == 0 {
		h.index = -1
		return
	}
	if h.index < 0 {
		h.index = 0
	}
	if h.index >= len(h.entries) {
		h.index = len(h.entries) - 1
	}
}

// observe records a URL change. replace=true updates the current entry in
// place (redirect of a navigation, Back/Forward confirmation). userNav=true
// marks the entry as a deliberate navigation that must never become an
// intermediate hop.
func (h *SimpleHistory) observe(pageURL string, userNav bool, replace bool) bool {
	pageURL = strings.TrimSpace(pageURL)
	if pageURL == "" {
		return false
	}
	at := h.clock()
	if len(h.entries) == 0 {
		h.entries = []simpleHistoryEntry{{URL: pageURL, At: at, Stable: true}}
		h.index = 0
		return true
	}
	h.clampIndex()
	if replace {
		cur := &h.entries[h.index]
		cur.URL = pageURL
		cur.Stable = true
		cur.Intermediate = false
		return true
	}

	cur := &h.entries[h.index]
	if samePageURL(cur.URL, pageURL) {
		// Theme/dark query variants of the same host+path never add entries.
		cur.URL = pageURL
		return true
	}
	if !userNav && !cur.Stable && at.Sub(cur.At) < historyFastTransition {
		// Automatic redirect/replace within 1500 ms: collapse the chain by
		// replacing the top entry so the final URL stays as a clean entry.
		cur.URL = pageURL
		cur.At = at
		cur.Intermediate = false
		return true
	}

	h.entries = h.entries[:h.index+1]
	if len(h.entries) >= maxInMemoryHistory {
		excess := len(h.entries) - maxInMemoryHistory + 1
		h.entries = h.entries[excess:]
		h.index -= excess
	}
	h.entries = append(h.entries, simpleHistoryEntry{URL: pageURL, At: at, Stable: userNav})
	h.index = len(h.entries) - 1
	return true
}

// isBackReRedirect reports whether pageURL is a bounce back to the page that
// Back just left, comparing normalized URLs. Such transitions are ignored
// during cooldown.
func (h *SimpleHistory) isBackReRedirect(pageURL string) bool {
	if h == nil || h.lastBackFrom == "" || h.lastBackAt.IsZero() {
		return false
	}
	if h.clock().Sub(h.lastBackAt) > historyBackCooldown {
		return false
	}
	return samePageURL(pageURL, h.lastBackFrom)
}

func (h *SimpleHistory) canBack() bool {
	h.clampIndex()
	for i := h.index - 1; i >= 0; i-- {
		if !h.entries[i].Intermediate {
			return true
		}
	}
	return false
}

func (h *SimpleHistory) canForward() bool {
	h.clampIndex()
	for i := h.index + 1; i < len(h.entries); i++ {
		if !h.entries[i].Intermediate {
			return true
		}
	}
	return false
}

// markBack records a Back attempt (including native history fallback) so the
// re-redirect cooldown starts even when the stack has no previous entry.
func (h *SimpleHistory) markBack() {
	if h == nil {
		return
	}
	h.clampIndex()
	h.lastBackAt = h.clock()
	if h.index >= 0 && h.index < len(h.entries) {
		h.lastBackFrom = h.entries[h.index].URL
	}
}

// back moves to the previous non-intermediate entry and starts the
// re-redirect cooldown.
func (h *SimpleHistory) back() (url string, index int, ok bool) {
	h.clampIndex()
	i := h.index - 1
	for i >= 0 && h.entries[i].Intermediate {
		i--
	}
	if i < 0 {
		return "", h.index, false
	}
	from := h.entries[h.index].URL
	h.index = i
	h.lastBackAt = h.clock()
	h.lastBackFrom = from
	return h.entries[i].URL, i, true
}

// forward moves to the next non-intermediate entry.
func (h *SimpleHistory) forward() (url string, index int, ok bool) {
	h.clampIndex()
	i := h.index + 1
	for i < len(h.entries) && h.entries[i].Intermediate {
		i++
	}
	if i >= len(h.entries) {
		return "", h.index, false
	}
	h.index = i
	return h.entries[i].URL, i, true
}

// ensureSimpleHistory returns the tab's filtered history, rebuilding it from
// the raw history for tabs created before the tracker existed.
func (t *Tab) ensureSimpleHistory() *SimpleHistory {
	if t.simple != nil {
		t.simple.clampIndex()
		return t.simple
	}
	h := &SimpleHistory{now: time.Now, index: -1}
	for i, u := range t.History {
		h.entries = append(h.entries, simpleHistoryEntry{URL: u, At: h.clock(), Stable: i == 0})
	}
	h.index = t.HistoryIndex
	h.clampIndex()
	t.simple = h
	return h
}
