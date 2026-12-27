package main

import (
	"testing"
	"time"
)

func TestSimpleHistorySkipsFastRedirectHops(t *testing.T) {
	now := time.Unix(1000, 0)
	h := newSimpleHistory("https://home.example/")
	h.now = func() time.Time { return now }

	now = now.Add(2 * time.Second)
	h.observe("https://stable.example/", true, false)
	now = now.Add(50 * time.Millisecond)
	h.observe("https://hop1.example/", false, false)
	now = now.Add(100 * time.Millisecond)
	h.observe("https://hop2.example/", false, false)
	now = now.Add(100 * time.Millisecond)
	h.observe("https://final.example/", false, false)

	if !h.canBack() {
		t.Fatalf("expected CanBack after redirect chain")
	}
	back, idx, ok := h.back()
	if !ok || back != "https://stable.example/" {
		t.Fatalf("back() = %q, %d, %v; want stable.example", back, idx, ok)
	}
	if !h.canBack() {
		t.Fatalf("expected CanBack to home from stable.example")
	}
	back, _, ok = h.back()
	if !ok || back != "https://home.example/" {
		t.Fatalf("second back() = %q; want home.example", back)
	}
	if h.canBack() {
		t.Fatalf("expected CanBack=false at home")
	}
	fwd, _, ok := h.forward()
	if !ok || fwd != "https://stable.example/" {
		t.Fatalf("forward() = %q; want stable.example (skip hops)", fwd)
	}
	fwd, _, ok = h.forward()
	if !ok || fwd != "https://final.example/" {
		t.Fatalf("second forward() = %q; want final.example", fwd)
	}
}

func TestSimpleHistoryKeepsSlowTransitions(t *testing.T) {
	now := time.Unix(2000, 0)
	h := newSimpleHistory("https://a.example/")
	h.now = func() time.Time { return now }

	now = now.Add(2 * time.Second)
	h.observe("https://b.example/", false, false)
	now = now.Add(2 * time.Second)
	h.observe("https://c.example/", false, false)

	back, _, ok := h.back()
	if !ok || back != "https://b.example/" {
		t.Fatalf("back() = %q; want b.example", back)
	}
}

func TestSimpleHistoryBackCooldownIgnoresReRedirect(t *testing.T) {
	now := time.Unix(3000, 0)
	h := newSimpleHistory("https://a.example/")
	h.now = func() time.Time { return now }

	now = now.Add(2 * time.Second)
	h.observe("https://b.example/", false, false)
	now = now.Add(2 * time.Second)
	h.observe("https://c.example/", false, false)

	if target, _, ok := h.back(); !ok || target != "https://b.example/" {
		t.Fatalf("back() = %q; want b.example", target)
	}
	// Confirm landing on b so the navigation mode is idle, then simulate a
	// fast JS/meta redirect back to c during cooldown.
	h.observe("https://b.example/", false, true)
	now = now.Add(100 * time.Millisecond)
	if !h.isBackReRedirect("https://c.example/") {
		t.Fatalf("expected cooldown to flag re-redirect to c.example")
	}
	now = now.Add(historyBackCooldown)
	if h.isBackReRedirect("https://c.example/") {
		t.Fatalf("expected cooldown to expire")
	}
}

func TestSimpleHistoryIgnoresThemeParamsAndBackBounce(t *testing.T) {
	now := time.Unix(4000, 0)
	h := newSimpleHistory("https://policies.google.com/")
	h.now = func() time.Time { return now }

	now = now.Add(2 * time.Second)
	h.observe("https://policies.google.com/terms?hl=pt", true, false)
	now = now.Add(500 * time.Millisecond)
	h.observe("https://policies.google.com/terms?hl=pt&client_theme=dark", false, false)
	if len(h.entries) != 2 {
		t.Fatalf("theme param created a new entry: %d entries", len(h.entries))
	}

	if target, _, ok := h.back(); !ok || target != "https://policies.google.com/" {
		t.Fatalf("back() = %q; want policies.google.com/", target)
	}
	h.observe("https://policies.google.com/", false, true)

	// Bounce back to the themed URL within 2000 ms after Back is ignored.
	now = now.Add(1500 * time.Millisecond)
	if !h.isBackReRedirect("https://policies.google.com/terms?hl=pt&client_theme=dark") {
		t.Fatalf("expected themed bounce to be ignored during 2000 ms cooldown")
	}
	now = now.Add(600 * time.Millisecond)
	if h.isBackReRedirect("https://policies.google.com/terms?hl=pt&client_theme=dark") {
		t.Fatalf("expected cooldown to expire after 2000 ms")
	}
}

func TestSimpleHistoryCollapsesThemeRedirectChain(t *testing.T) {
	now := time.Unix(5000, 0)
	h := newSimpleHistory("https://home.example/")
	h.now = func() time.Time { return now }

	now = now.Add(2 * time.Second)
	h.observe("https://policies.google.com/privacy?hl=pt-PT&fg=1&client_theme=dark", true, false)
	// Site rewrites the URL without the theme param; no extra entry.
	now = now.Add(400 * time.Millisecond)
	h.observe("https://policies.google.com/privacy?hl=pt-PT&fg=1", false, false)
	if len(h.entries) != 2 {
		t.Fatalf("theme variant created a new entry: %d entries", len(h.entries))
	}
	// Automatic redirect chain (< 1500 ms) collapses onto the top entry.
	now = now.Add(150 * time.Millisecond)
	h.observe("https://policies.google.com/redirect-hop", false, false)
	now = now.Add(150 * time.Millisecond)
	h.observe("https://google.com/", false, false)
	if len(h.entries) != 3 {
		t.Fatalf("redirect chain was not collapsed: %d entries", len(h.entries))
	}
	if h.entries[h.index].URL != "https://google.com/" {
		t.Fatalf("top entry = %q; want final chain URL", h.entries[h.index].URL)
	}
	for _, e := range h.entries {
		if e.URL == "https://policies.google.com/redirect-hop" {
			t.Fatalf("redirect hop was kept as an intermediate entry: %+v", h.entries)
		}
	}

	back, _, ok := h.back()
	if !ok || back != "https://policies.google.com/privacy?hl=pt-PT&fg=1" {
		t.Fatalf("back() = %q; want the themed policies page", back)
	}
}

func TestSimpleHistoryMarkBackStartsCooldown(t *testing.T) {
	now := time.Unix(6000, 0)
	h := newSimpleHistory("https://only.example/")
	h.now = func() time.Time { return now }

	if _, _, ok := h.back(); ok {
		t.Fatalf("expected empty back on single entry")
	}
	h.markBack()
	h.entries = append(h.entries, simpleHistoryEntry{URL: "https://next.example/", At: now})
	h.index = 1
	now = now.Add(100 * time.Millisecond)
	if !h.isBackReRedirect("https://only.example/") {
		t.Fatalf("expected markBack to start a 2000 ms cooldown")
	}
}

func TestBackSkipsFastRedirectInUI(t *testing.T) {
	fw := newFakeWebView()
	ui := NewUI(fw, DefaultConfig())
	if err := ui.Setup(); err != nil {
		t.Fatalf("Setup() error = %v", err)
	}
	ui.Start()
	tab := ui.tabs.Active()
	clock := time.Now()
	tab.simple.now = func() time.Time { return clock }

	ui.RecordURL("https://duckduckgo.com/lite/")
	clock = clock.Add(2 * time.Second)
	ui.Navigate("example.com")
	ui.RecordURL("https://example.com/")

	// Redirect chain: hop1 and hop2 are intermediate, final is the landing page.
	clock = clock.Add(2 * time.Second)
	ui.RecordURL("https://hop1.example/")
	clock = clock.Add(100 * time.Millisecond)
	ui.RecordURL("https://hop2.example/")
	clock = clock.Add(100 * time.Millisecond)
	st := ui.RecordURL("https://final.example/")
	if st.URL != "https://final.example/" {
		t.Fatalf("unexpected URL after redirect chain: %+v", st)
	}

	st = ui.Back()
	if st.URL != "https://example.com/" {
		t.Fatalf("Back() = %+v; want https://example.com/ (skip redirect hops)", st)
	}
	if !st.CanBack || !st.CanForward {
		t.Fatalf("unexpected Back/Forward flags after Back: %+v", st)
	}

	// Destination confirms load, then a fast re-redirect back must be ignored.
	ui.RecordURL("https://example.com/")
	clock = clock.Add(100 * time.Millisecond)
	st = ui.RecordURL("https://final.example/")
	if st.URL != "https://example.com/" {
		t.Fatalf("fast re-redirect after Back was not ignored: %+v", st)
	}
}
