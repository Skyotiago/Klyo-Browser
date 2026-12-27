package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	webview "github.com/webview/webview_go"
)

type fakeWebView struct {
	navigated []string
	evaled    []string
	titles    []string
	inits     []string
	bound     map[string]interface{}
}

func newFakeWebView() *fakeWebView {
	return &fakeWebView{bound: map[string]interface{}{}}
}

func (f *fakeWebView) Run()                                   {}
func (f *fakeWebView) Terminate()                             {}
func (f *fakeWebView) Dispatch(fn func())                     { fn() }
func (f *fakeWebView) Destroy()                               {}
func (f *fakeWebView) Window() unsafe.Pointer                 { return nil }
func (f *fakeWebView) SetTitle(title string)                  { f.titles = append(f.titles, title) }
func (f *fakeWebView) SetSize(int, int, webview.Hint)         {}
func (f *fakeWebView) Navigate(url string)                    { f.navigated = append(f.navigated, url) }
func (f *fakeWebView) SetHtml(string)                         {}
func (f *fakeWebView) Init(js string)                         { f.inits = append(f.inits, js) }
func (f *fakeWebView) Eval(js string)                         { f.evaled = append(f.evaled, js) }
func (f *fakeWebView) Bind(name string, fn interface{}) error { f.bound[name] = fn; return nil }
func (f *fakeWebView) Unbind(name string) error               { delete(f.bound, name); return nil }

type fakeBackend struct {
	mode          string
	ensured       []int
	activated     []int
	closed        []int
	boundExisting []int
	chromeFocused int
	chromeHeight  int
	released      int
	inner         *LightBackend
}

func newFakeBackend(w webview.WebView, mode string) *fakeBackend {
	return &fakeBackend{mode: NormalizeTabMode(mode), inner: NewLightBackend(w)}
}

func (b *fakeBackend) Mode() string                  { return b.mode }
func (b *fakeBackend) SetMode(m string)              { b.mode = NormalizeTabMode(m) }
func (b *fakeBackend) Init(js string) error          { return b.inner.Init(js) }
func (b *fakeBackend) SetupChrome(_, _ string, h int) { b.chromeHeight = h }
func (b *fakeBackend) Start(t *Tab)                  { b.inner.Start(t) }
func (b *fakeBackend) EnsureTab(t *Tab)              { b.ensured = append(b.ensured, t.ID) }
func (b *fakeBackend) ActivateTab(t *Tab, r bool) {
	b.activated = append(b.activated, t.ID)
	b.inner.ActivateTab(t, r && b.mode == TabModeLight)
}
func (b *fakeBackend) CloseTab(id int)           { b.closed = append(b.closed, id) }
func (b *fakeBackend) Navigate(id int, u string) { b.inner.Navigate(id, u) }
func (b *fakeBackend) Reload(id int, u string)   { b.inner.Reload(id, u) }
func (b *fakeBackend) EvalChrome(js string)      { b.inner.EvalChrome(js) }
func (b *fakeBackend) EvalActive(js string)      { b.inner.EvalActive(js) }
func (b *fakeBackend) EvalTab(id int, js string) { b.inner.EvalTab(id, js) }
func (b *fakeBackend) FocusChrome()              { b.chromeFocused++ }
func (b *fakeBackend) SetChromeHeight(h int)     { b.chromeHeight = h }
func (b *fakeBackend) SetTitle(title string)     { b.inner.SetTitle(title) }
func (b *fakeBackend) Dispatch(fn func())        { b.inner.Dispatch(fn) }
func (b *fakeBackend) ReleaseExtra()             { b.released++ }
func (b *fakeBackend) BindExistingTab(t *Tab)    { b.boundExisting = append(b.boundExisting, t.ID) }

func TestResolveInput(t *testing.T) {
	cfg := DefaultConfig()
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"https://duckduckgo.com/lite", "https://duckduckgo.com/lite"},
		{"http://example.com/a?b=1", "http://example.com/a?b=1"},
		{"example.com", "https://example.com"},
		{"duckduckgo.com/lite", "https://duckduckgo.com/lite"},
		{"localhost:8080", "http://localhost:8080"},
		{"127.0.0.1:3000/api", "http://127.0.0.1:3000/api"},
		{"golang webview", "https://duckduckgo.com/lite/?q=golang+webview"},
		{"olá mundo", "https://duckduckgo.com/lite/?q=ol%C3%A1+mundo"},
		{"javascript:alert(1)", "https://duckduckgo.com/lite/?q=javascript%3Aalert%281%29"},
		{"velo", "https://duckduckgo.com/lite/?q=velo"},
	}

	for _, tc := range cases {
		got := ResolveInput(tc.in, cfg)
		if got != tc.want {
			t.Errorf("ResolveInput(%q) = %q; want %q", tc.in, got, tc.want)
		}
	}
}

func TestEmbeddedChrome(t *testing.T) {
	css, body := extractChromeParts(embeddedIndexHTML)
	for _, token := range []string{
		"height: 100vh", "overflow: hidden", "flex: 0 0 auto", "z-index: 20",
		"flex: 1", "min-height: 0", "#velo-bar", "#velo-tabs", ".velo-tab.is-active",
		".velo-btn:disabled", "opacity: 0.35", "pointer-events: none",
		"#velo-settings-modal", ".velo-seg-btn.is-selected",
	} {
		if !strings.Contains(css, token) {
			t.Fatalf("expected %q in extracted CSS", token)
		}
	}
	for _, token := range []string{
		`id="velo-shell"`, `id="velo-chrome"`, `id="velo-viewport"`,
		`id="velo-tab-list"`, `id="velo-new-tab"`,
		`id="velo-url"`, `id="velo-back"`, `id="velo-forward"`, `id="velo-reload"`,
		`id="velo-settings-btn"`, `id="velo-settings-modal"`,
		`id="velo-mode-light"`, `id="velo-mode-real"`,
		`id="velo-lang-pt"`, `id="velo-lang-en"`, `id="velo-save-settings"`,
	} {
		if !strings.Contains(body, token) {
			t.Fatalf("missing expected toolbar control %q in extracted body", token)
		}
	}

	chromeScript := buildChromeScript(DefaultConfig())
	for _, token := range []string{
		"klyoNavigate", "klyoBack", "klyoForward",
		"klyoGetNavState", "klyoNewTab", "klyoCloseTab",
		"klyoSwitchTab", "klyoNextTab", "klyoPrevTab", "klyoSetSettings",
		"klyoSetSettingsOpen", "__veloSetNavState", "applyLanguage",
		"backBtn.disabled = !canBack", "forwardBtn.disabled = !canForward",
		`key === "tab"`, `key === "t"`, `key === "w"`, "Escape",
	} {
		if !strings.Contains(chromeScript, token) {
			t.Fatalf("missing expected token %q in chrome script", token)
		}
	}

	contentScript := buildContentInitScript(DefaultConfig())
	for _, token := range []string{
		"klyoRecordURL", "klyoUpdateTitle", "klyoRecordScroll",
		"klyoFocusAddressBar", "__veloRestoreScroll", "pushState",
	} {
		if !strings.Contains(contentScript, token) {
			t.Fatalf("missing expected token %q in content script", token)
		}
	}
}

func TestHistoryBackForwardSync(t *testing.T) {
	fw := newFakeWebView()
	cfg := DefaultConfig()
	ui := NewUI(fw, cfg)
	if err := ui.Setup(); err != nil {
		t.Fatalf("Setup() error = %v", err)
	}

	ui.Start()
	st := ui.NavState()
	if st.URL != "https://duckduckgo.com/lite" || st.CanBack || st.CanForward {
		t.Fatalf("unexpected initial NavState: %+v", st)
	}
	if st.TabMode != TabModeLight || st.Language != LangPT || st.SaveSettings {
		t.Fatalf("expected default light/pt without persistence, got %+v", st)
	}

	tab := ui.tabs.Active()
	// Trailing slash from server should replace slot 0 instead of pushing a duplicate.
	st = ui.RecordURL("https://duckduckgo.com/lite/")
	if len(tab.History) != 1 || tab.HistoryIndex != 0 || st.CanBack || st.CanForward {
		t.Fatalf("unexpected state after slash redirect: %+v (history=%v)", st, tab.History)
	}

	// Back at the start must stay on HomeURL and keep buttons disabled.
	st = ui.Back()
	if st.URL != "https://duckduckgo.com/lite/" || st.CanBack || st.CanForward {
		t.Fatalf("Back() at index 0 = %+v; want home URL with disabled buttons", st)
	}
	if last := fw.evaled[len(fw.evaled)-1]; !strings.Contains(last, `"canBack":false`) || !strings.Contains(last, `"canForward":false`) {
		t.Fatalf("expected nav state sync on Back at index 0, got %q", last)
	}

	// Navigate via address bar and simulate redirect.
	st = ui.Navigate("example.com")
	if st.URL != "https://example.com" || !st.CanBack || st.CanForward {
		t.Fatalf("Navigate(example.com) = %+v", st)
	}
	st = ui.RecordURL("https://www.example.com/")
	if len(tab.History) != 2 || tab.History[1] != "https://www.example.com/" || !st.CanBack || st.CanForward {
		t.Fatalf("unexpected state after redirect: %+v (history=%v)", st, tab.History)
	}

	// Navigate via in-page link.
	st = ui.RecordURL("https://go.dev/doc/")
	if len(tab.History) != 3 || tab.HistoryIndex != 2 || !st.CanBack || st.CanForward {
		t.Fatalf("unexpected state after link click: %+v (history=%v)", st, tab.History)
	}

	// Back to www.example.com, ignoring late event from outgoing page.
	st = ui.Back()
	if st.URL != "https://www.example.com/" || !st.CanBack || !st.CanForward {
		t.Fatalf("first Back() = %+v; want www.example.com with both enabled", st)
	}
	if got := ui.RecordURL("https://go.dev/doc/"); got.URL != "https://www.example.com/" || !got.CanBack || !got.CanForward {
		t.Fatalf("late outgoing RecordURL overwrote state: %+v", got)
	}
	if last := fw.evaled[len(fw.evaled)-1]; !strings.Contains(last, `"canBack":true`) || !strings.Contains(last, `"canForward":true`) {
		t.Fatalf("expected nav state sync on Back, got %q", last)
	}
	// Destination confirms load; forward history must stay intact.
	st = ui.RecordURL("https://www.example.com/")
	if len(tab.History) != 3 || tab.HistoryIndex != 1 || !st.CanBack || !st.CanForward {
		t.Fatalf("Back() lost forward history: %+v (history=%v)", st, tab.History)
	}

	// Blank / about:blank updates must never clear current URL.
	if got := ui.RecordURL("about:blank"); got.URL != "https://www.example.com/" {
		t.Fatalf("about:blank overwrote CurrentURL: %+v", got)
	}
	if got := ui.UpdateTitle("Example", ""); got.URL != "https://www.example.com/" {
		t.Fatalf("empty URL overwrote CurrentURL: %+v", got)
	}

	// Second Back goes to home URL (CanBack=false, CanForward=true).
	st = ui.Back()
	if st.URL != "https://duckduckgo.com/lite/" || st.CanBack || !st.CanForward {
		t.Fatalf("second Back() = %+v; want home URL with CanBack=false, CanForward=true", st)
	}
	ui.RecordURL("https://duckduckgo.com/lite/")

	// Forward steps back through history cleanly.
	st = ui.Forward()
	if st.URL != "https://www.example.com/" || !st.CanBack || !st.CanForward {
		t.Fatalf("first Forward() = %+v", st)
	}
	ui.RecordURL("https://www.example.com/")
	st = ui.Forward()
	if st.URL != "https://go.dev/doc/" || !st.CanBack || st.CanForward {
		t.Fatalf("second Forward() = %+v; want go.dev with CanForward=false", st)
	}
	ui.RecordURL("https://go.dev/doc/")

	// Forward at end stays on active URL.
	st = ui.Forward()
	if st.URL != "https://go.dev/doc/" || !st.CanBack || st.CanForward {
		t.Fatalf("Forward() at end = %+v", st)
	}
}

func TestTabsIsolationScrollAndLifecycle(t *testing.T) {
	fw := newFakeWebView()
	cfg := DefaultConfig()
	ui := NewUI(fw, cfg)
	if err := ui.Setup(); err != nil {
		t.Fatalf("Setup() error = %v", err)
	}

	ui.Start()
	tab1ID := ui.NavState().ActiveTabID
	ui.Navigate("example.com")
	ui.RecordURL("https://example.com/")
	ui.UpdateTitle("Página de Exemplo Muito Comprida para Teste", "https://example.com/")
	ui.RecordURL("https://go.dev/")
	ui.Back() // now on example.com with CanBack=true, CanForward=true
	ui.RecordURL("https://example.com/")
	ui.RecordScroll(420)

	// Open second tab -> defaults to https://lite.duckduckgo.com/lite with empty history and ScrollY 0.
	st := ui.NewTab()
	tab2ID := st.ActiveTabID
	if tab2ID == tab1ID || len(st.Tabs) != 2 {
		t.Fatalf("expected 2 tabs with distinct IDs, got %+v", st)
	}
	if st.URL != "https://lite.duckduckgo.com/lite" || st.CanBack || st.CanForward || st.ScrollY != 0 {
		t.Fatalf("unexpected new tab state: %+v", st)
	}
	// Late event from tab 1 must not pollute tab 2.
	st = ui.RecordURL("https://example.com/")
	if st.URL != "https://lite.duckduckgo.com/lite" || st.CanBack || st.CanForward {
		t.Fatalf("outgoing tab 1 event polluted tab 2: %+v", st)
	}
	ui.RecordURL("https://lite.duckduckgo.com/lite")

	// Switch back to tab 1 -> restores URL, ScrollY, and both Back/Forward enabled.
	st = ui.SwitchTab(tab1ID)
	if st.ActiveTabID != tab1ID || st.URL != "https://example.com/" || !st.CanBack || !st.CanForward || st.ScrollY != 420 {
		t.Fatalf("switching back to tab 1 failed: %+v", st)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(fw.navigated) > 0 && fw.navigated[len(fw.navigated)-1] == "https://example.com/" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if lastNav := fw.navigated[len(fw.navigated)-1]; lastNav != "https://example.com/" {
		t.Fatalf("expected WebView Navigate to tab 1 URL, got %q", lastNav)
	}

	// NextTab / PrevTab cycle cleanly.
	st = ui.NextTab()
	if st.ActiveTabID != tab2ID {
		t.Fatalf("NextTab() = %d; want %d", st.ActiveTabID, tab2ID)
	}
	st = ui.NextTab()
	if st.ActiveTabID != tab1ID {
		t.Fatalf("NextTab() wrap = %d; want %d", st.ActiveTabID, tab1ID)
	}
	st = ui.PrevTab()
	if st.ActiveTabID != tab2ID {
		t.Fatalf("PrevTab() wrap = %d; want %d", st.ActiveTabID, tab2ID)
	}

	// Close tab 1 while tab 2 is active -> tab 2 remains active with 1 tab left.
	st = ui.CloseTab(tab1ID)
	if len(st.Tabs) != 1 || st.ActiveTabID != tab2ID {
		t.Fatalf("expected only tab 2 remaining, got %+v", st)
	}

	// Close the last tab -> replaced with a fresh DuckDuckGo Lite tab.
	st = ui.CloseTab(tab2ID)
	if len(st.Tabs) != 1 || st.ActiveTabID == tab2ID {
		t.Fatalf("closing last tab should replace it with a new tab, got %+v", st)
	}
	if st.URL != "https://lite.duckduckgo.com/lite" || st.CanBack || st.CanForward {
		t.Fatalf("replacement tab has unexpected state: %+v", st)
	}
}

func TestSettingsSwitchLanguageAndBackgroundMessages(t *testing.T) {
	fw := newFakeWebView()
	cfg := DefaultConfig()
	var fb *fakeBackend
	ui := NewUI(fw, cfg)
	ui.backendFactory = func(w webview.WebView, mode string, _ bool, _ TabMessageHandler) TabBackend {
		fb = newFakeBackend(w, mode)
		return fb
	}
	ui.backend = ui.backendFactory(fw, TabModeLight, false, ui.handleTabMessage)
	if err := ui.Setup(); err != nil {
		t.Fatalf("Setup() error = %v", err)
	}
	ui.Start()
	tab1ID := ui.NavState().ActiveTabID

	// FocusAddressBar and SetSettingsOpen call into backend cleanly.
	ui.FocusAddressBar()
	if fb.chromeFocused != 1 {
		t.Fatalf("expected FocusChrome called once, got %d", fb.chromeFocused)
	}
	ui.SetSettingsOpen(true)
	if fb.chromeHeight <= cfg.ToolbarHeight {
		t.Fatalf("expected expanded chrome height when settings open, got %d", fb.chromeHeight)
	}
	ui.SetSettingsOpen(false)
	if fb.chromeHeight != cfg.ToolbarHeight {
		t.Fatalf("expected restored chrome height %d, got %d", cfg.ToolbarHeight, fb.chromeHeight)
	}

	// Switch Light -> Real and PT -> EN (in memory only, no JSON written).
	st := ui.SetSettings(TabModeReal, LangEN, false)
	if st.TabMode != TabModeReal || st.Language != LangEN || st.SaveSettings {
		t.Fatalf("expected real/en without persistence, got %+v", st)
	}
	if len(fb.boundExisting) != 1 || fb.boundExisting[0] != tab1ID {
		t.Fatalf("expected real mode bound to tab %d, got %+v", tab1ID, fb.boundExisting)
	}

	// Open second tab in Real mode.
	st = ui.NewTab()
	tab2ID := st.ActiveTabID
	if tab2ID == tab1ID {
		t.Fatalf("expected distinct tab2 ID")
	}

	// Simulate background tab 1 updating title via script message: must not change active tab or URL.
	ui.handleTabMessage(tab1ID, "klyoUpdateTitle", `["Background Title","https://duckduckgo.com/lite/"]`)
	after := ui.NavState()
	if after.ActiveTabID != tab2ID || after.URL != "https://lite.duckduckgo.com/lite" {
		t.Fatalf("background tab message hijacked active tab: %+v", after)
	}
	if after.Tabs[0].Title != "Background Title" {
		t.Fatalf("expected tab 1 title updated, got %+v", after.Tabs)
	}

	// Switch Real -> Light: extra real WebViews must be released.
	st = ui.SetSettings(TabModeLight, LangPT, false)
	if st.TabMode != TabModeLight || st.Language != LangPT {
		t.Fatalf("expected light/pt after switch, got %+v", st)
	}
	if fb.released != 1 {
		t.Fatalf("expected ReleaseExtra called once on real->light switch, got %d", fb.released)
	}
}

func TestOptionalSettingsPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")

	// Missing file keeps defaults.
	cfg := DefaultConfig()
	loadSettingsFromPath(&cfg, path)
	if cfg.TabMode != TabModeLight || cfg.Language != LangPT || cfg.SaveSettings {
		t.Fatalf("expected defaults with missing file, got %+v", cfg)
	}

	// Save enabled writes only tabMode, language, and saveSettings (no history).
	cfg.TabMode = TabModeReal
	cfg.Language = LangEN
	cfg.SaveSettings = true
	if err := applySettingsPersistenceAt(cfg, path); err != nil {
		t.Fatalf("save failed: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved settings failed: %v", err)
	}
	if strings.Contains(strings.ToLower(string(raw)), "history") ||
		!strings.Contains(string(raw), `"real"`) ||
		!strings.Contains(string(raw), `"en"`) {
		t.Fatalf("unexpected settings JSON content: %s", string(raw))
	}

	// Loading reads saved settings back.
	loaded := DefaultConfig()
	loadSettingsFromPath(&loaded, path)
	if loaded.TabMode != TabModeReal || loaded.Language != LangEN || !loaded.SaveSettings {
		t.Fatalf("expected real/en loaded from JSON, got %+v", loaded)
	}

	// Disabling SaveSettings removes the file.
	loaded.SaveSettings = false
	if err := applySettingsPersistenceAt(loaded, path); err != nil {
		t.Fatalf("disable persistence failed: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected settings file removed when SaveSettings=false, err=%v", err)
	}
}
