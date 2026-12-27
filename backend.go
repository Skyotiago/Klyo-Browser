package main

import (
	webview "github.com/webview/webview_go"
)

// TabMessageHandler handles RPC messages sent by the native GtkBox chrome WebView
// and secondary live WebViews in Real mode.
type TabMessageHandler func(tabID int, method string, argsJSON string) (interface{}, bool)

// TabBackend abstracts how tabs and the topbar chrome are hosted so UI state
// stays decoupled from WebView / GTK lifecycle details.
type TabBackend interface {
	Mode() string
	Init(contentJS string) error
	// SetupChrome mounts a dedicated topbar WebView (GtkBox on Linux) when supported.
	SetupChrome(chromeHTML string, chromeJS string, toolbarHeight int)
	Start(tab *Tab)
	EnsureTab(tab *Tab)
	ActivateTab(tab *Tab, reloadIfNeeded bool)
	CloseTab(tabID int)
	Navigate(tabID int, targetURL string)
	Reload(tabID int, fallbackURL string)
	EvalChrome(js string)
	EvalActive(js string)
	EvalTab(tabID int, js string)
	FocusChrome()
	SetChromeHeight(height int)
	SetTitle(title string)
	Dispatch(fn func())
	// ReleaseExtra frees any secondary WebViews when switching back to Light mode
	// without destroying the primary webview_go instance or chrome bar.
	ReleaseExtra()
}

// LightBackend hosts all logical tabs inside a single shared webview_go instance.
// On non-Linux platforms where GtkBox is unavailable, chrome is injected via contentJS
// inside a flex-column shell fallback (sites like YouTube that block iframes via
// X-Frame-Options/CSP require the native GtkBox split used on Linux in backend_linux.go).
type LightBackend struct {
	w webview.WebView
}

// NewLightBackend returns a single-WebView backend.
func NewLightBackend(w webview.WebView) *LightBackend {
	return &LightBackend{w: w}
}

func (b *LightBackend) Mode() string { return TabModeLight }

func (b *LightBackend) Init(contentJS string) error {
	b.w.Init(contentJS)
	return nil
}

func (b *LightBackend) SetupChrome(_ string, _ string, _ int) {}

func (b *LightBackend) Start(tab *Tab) {
	if tab == nil {
		return
	}
	b.w.Navigate(tab.URL)
}

func (b *LightBackend) EnsureTab(_ *Tab) {}

func (b *LightBackend) ActivateTab(tab *Tab, reloadIfNeeded bool) {
	if tab == nil || !reloadIfNeeded {
		return
	}
	target := tab.URL
	b.w.Dispatch(func() {
		b.w.Navigate(target)
	})
}

func (b *LightBackend) CloseTab(_ int) {}

func (b *LightBackend) Navigate(_ int, targetURL string) {
	b.w.Dispatch(func() {
		b.w.Navigate(targetURL)
	})
}

// StopLoading cancels any in-flight navigation before Back/Forward loads a new URL.
func (b *LightBackend) StopLoading(_ int) {
	b.w.Dispatch(func() {
		b.w.Eval("window.stop();")
	})
}

func (b *LightBackend) Reload(_ int, fallbackURL string) {
	js := "if (!window.location.href || window.location.href === 'about:blank') { window.location.replace(" + quoteJSString(fallbackURL) + "); } else { window.location.reload(); }"
	b.w.Dispatch(func() {
		b.w.Eval(js)
	})
}

func (b *LightBackend) EvalChrome(js string) {
	b.EvalActive(js)
}

func (b *LightBackend) EvalActive(js string) {
	b.w.Dispatch(func() {
		b.w.Eval(js)
	})
}

func (b *LightBackend) EvalTab(_ int, js string) {
	b.EvalActive(js)
}

func (b *LightBackend) FocusChrome() {}

func (b *LightBackend) SetChromeHeight(_ int) {}

func (b *LightBackend) SetTitle(title string) {
	b.w.Dispatch(func() {
		b.w.SetTitle(title)
	})
}

func (b *LightBackend) Dispatch(fn func()) {
	b.w.Dispatch(fn)
}

func (b *LightBackend) ReleaseExtra() {}
