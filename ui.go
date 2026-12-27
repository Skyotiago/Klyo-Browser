package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	webview "github.com/webview/webview_go"
)

var veloDebugMu sync.Mutex

// veloDbg writes diagnostic lines to stderr with a fixed prefix and timestamp.
// It is shared by ui.go and backend_linux.go and stays a no-op on other files.
func veloDbg(format string, args ...interface{}) {
	ts := time.Now().Format("2006-01-02T15:04:05.000")
	line := fmt.Sprintf(format, args...)
	veloDebugMu.Lock()
	fmt.Fprintf(os.Stderr, "[VELO-DBG] %s %s\n", ts, line)
	veloDebugMu.Unlock()
}

//go:embed assets/index.html
var embeddedIndexHTML string

type navMode uint8

const (
	navIdle navMode = iota
	navNavigate
	navHistory
	navTabSwitch
)

// NavState represents the current in-memory navigation, tab, and settings state exposed to the UI.
type NavState struct {
	URL          string       `json:"url"`
	CanBack      bool         `json:"canBack"`
	CanForward   bool         `json:"canForward"`
	ActiveTabID  int          `json:"activeTabId"`
	Tabs         []TabSummary `json:"tabs"`
	TabMode      string       `json:"tabMode"`
	Language     string       `json:"language"`
	SaveSettings bool         `json:"saveSettings"`
	ScrollY      int          `json:"scrollY"`
}

// BackendFactory creates a TabBackend for the requested tab mode.
type BackendFactory func(w webview.WebView, mode string, debug bool, handler TabMessageHandler) TabBackend

// UI manages the minimalist browser chrome, RPC bindings, in-memory tabs/history,
// settings modal, language i18n, URL synchronization, and keyboard shortcuts.
type UI struct {
	w              webview.WebView
	cfg            Config
	backendFactory BackendFactory

	mu        sync.Mutex
	backend   TabBackend
	tabs      *TabManager
	contentJS string
	chromeJS  string
	navMode      navMode
	prevURL      string
	settingsOpen bool
}

// NewUI creates a new UI controller bound to the given WebView and Config.
// All tabs and history are kept exclusively in memory for the lifetime of the window.
func NewUI(w webview.WebView, cfg Config) *UI {
	cfg.TabMode = NormalizeTabMode(cfg.TabMode)
	cfg.Language = NormalizeLanguage(cfg.Language)
	ui := &UI{
		w:              w,
		cfg:            cfg,
		backendFactory: NewTabBackend,
		tabs:           NewTabManager(),
	}
	ui.backend = ui.backendFactory(w, cfg.TabMode, cfg.Debug, ui.handleTabMessage)
	return ui
}

// Setup binds Go navigation, tab, and settings handlers and configures both the
// dedicated topbar chrome WebView (GtkBox on Linux) and content WebViews.
func (u *UI) Setup() error {
	bindings := map[string]interface{}{
		"klyoNavigate":        u.Navigate,
		"klyoBack":            u.Back,
		"klyoForward":         u.Forward,
		"klyoReload":          u.Reload,
		"klyoHome":            u.Home,
		"klyoUpdateTitle":     u.UpdateTitle,
		"klyoRecordURL":       u.RecordURL,
		"klyoRecordScroll":    u.RecordScroll,
		"klyoGetCurrentURL":   u.CurrentURL,
		"klyoGetNavState":     u.NavState,
		"klyoNewTab":          u.NewTab,
		"klyoCloseTab":        u.CloseTab,
		"klyoSwitchTab":       u.SwitchTab,
		"klyoNextTab":         u.NextTab,
		"klyoPrevTab":         u.PrevTab,
		"klyoSetSettings":     u.SetSettings,
		"klyoSetSettingsOpen": u.SetSettingsOpen,
		"klyoFocusAddressBar": u.FocusAddressBar,
	}

	for name, fn := range bindings {
		if err := u.w.Bind(name, fn); err != nil {
			return fmt.Errorf("bind %s: %w", name, err)
		}
	}

	if _, body := extractChromeParts(embeddedIndexHTML); body == "" {
		return fmt.Errorf("embedded assets/index.html is missing <body> content")
	}

	chromeJS := buildChromeScript(u.cfg)
	contentJS := buildContentInitScript(u.cfg)

	u.mu.Lock()
	u.chromeJS = chromeJS
	u.contentJS = contentJS
	backend := u.backend
	u.mu.Unlock()

	backend.SetupChrome(embeddedIndexHTML, chromeJS, u.cfg.ToolbarHeight)
	return backend.Init(contentJS)
}

// Start creates the initial tab at HomeURL and navigates via the active TabBackend.
func (u *UI) Start() {
	startURL := strings.TrimSpace(u.cfg.HomeURL)
	if startURL == "" {
		startURL = defaultHomeURL
	}

	u.mu.Lock()
	u.tabs = NewTabManager()
	tab := u.tabs.Create(startURL)
	u.prevURL = ""
	u.navMode = navNavigate
	backend := u.backend
	state := u.navStateLocked()
	u.mu.Unlock()

	backend.Start(tab)
	u.syncUIState(state)
}

// CurrentURL returns the authoritative non-empty active URL kept in memory.
func (u *UI) CurrentURL() string {
	return u.NavState().URL
}

// NavState returns the active tab URL, Back/Forward availability, tab summaries, and settings.
func (u *UI) NavState() NavState {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.navStateLocked()
}

// FocusAddressBar focuses the dedicated topbar chrome view and selects the URL input.
func (u *UI) FocusAddressBar() {
	u.mu.Lock()
	backend := u.backend
	u.mu.Unlock()
	backend.FocusChrome()
	backend.EvalChrome("if (typeof window.__veloFocusAddressBar === 'function') window.__veloFocusAddressBar();")
}

// SetSettingsOpen toggles the Settings panel. Backends that support the native
// GtkOverlay drawer (Linux) show it over the page without resizing the chrome;
// other backends keep the legacy chrome-height fallback.
func (u *UI) SetSettingsOpen(open bool) {
	u.mu.Lock()
	backend := u.backend
	h := u.cfg.ToolbarHeight
	lang := u.cfg.Language
	mode := u.cfg.TabMode
	save := u.cfg.SaveSettings
	u.settingsOpen = open
	u.mu.Unlock()

	if h <= 0 {
		h = 72
	}

	if panel, ok := backend.(interface {
		SetSettingsPanel(open bool, lang string, mode string, save bool)
	}); ok {
		panel.SetSettingsPanel(open, lang, mode, save)
		return
	}

	if open {
		backend.SetChromeHeight(h + 280)
	} else {
		backend.SetChromeHeight(h)
	}
}

func (u *UI) syncSettingsPanel(lang, mode string, save bool) {
	u.mu.Lock()
	backend := u.backend
	open := u.settingsOpen
	u.mu.Unlock()
	if panel, ok := backend.(interface {
		SetSettingsPanel(open bool, lang string, mode string, save bool)
	}); ok {
		panel.SetSettingsPanel(open, lang, mode, save)
	}
}

// SetSettings updates tab mode (light/real), language (pt/en), and optional settings persistence.
func (u *UI) SetSettings(tabMode string, language string, saveSettings bool) NavState {
	mode := NormalizeTabMode(tabMode)
	lang := NormalizeLanguage(language)

	u.mu.Lock()
	prevMode := u.cfg.TabMode
	prevLang := u.cfg.Language
	prevSave := u.cfg.SaveSettings
	backend := u.backend
	u.mu.Unlock()

	// Switching Real -> Light must warn first and keep the active tab untouched.
	if prevMode == TabModeReal && mode == TabModeLight {
		if confirmer, ok := backend.(interface{ ConfirmRealToLight(string) bool }); ok {
			if !confirmer.ConfirmRealToLight(lang) {
				u.syncSettingsPanel(prevLang, prevMode, prevSave)
				state := u.NavState()
				u.syncUIState(state)
				return state
			}
		}
	}

	u.mu.Lock()
	u.cfg.TabMode = mode
	u.cfg.Language = lang
	u.cfg.SaveSettings = saveSettings
	cfgCopy := u.cfg
	backend = u.backend
	active := u.ensureActiveTabLocked()
	activeID := active.ID
	tabs := append([]*Tab(nil), u.tabs.tabs...)
	activeIdx := u.tabs.active
	u.mu.Unlock()

	_ = ApplySettingsPersistence(cfgCopy)

	if prevMode != mode {
		veloDbg("ui: SetSettings mode=%s->%s lang=%s activeTab=%d", prevMode, mode, lang, activeID)
		if prevMode == TabModeReal && mode == TabModeLight {
			// Reload only the tabs whose index differs from the active tab index.
			// The active tab is explicitly ignored and never refreshed here.
			for i, tab := range tabs {
				if tab == nil || i == activeIdx || tab.ID == activeID {
					continue
				}
				target := tab.URL
				if isBlankURL(target) {
					target = cfgCopy.HomeURL
				}
				backend.Reload(tab.ID, target)
			}
		}
		if setter, ok := backend.(interface{ SetMode(string) }); ok {
			if mode == TabModeLight {
				backend.ReleaseExtra()
			}
			setter.SetMode(mode)
			if mode == TabModeReal {
				if binder, ok := backend.(interface{ BindExistingTab(*Tab) }); ok {
					binder.BindExistingTab(active)
				}
			} else {
				// Do not navigate/reload the active tab when switching to Light.
				backend.ActivateTab(active, false)
			}
		} else {
			backend.ReleaseExtra()
			next := u.backendFactory(u.w, mode, cfgCopy.Debug, u.handleTabMessage)
			_ = next.Init(u.contentJS)
			u.mu.Lock()
			u.backend = next
			u.mu.Unlock()
			next.ActivateTab(active, mode == TabModeReal)
		}

		u.mu.Lock()
		u.navMode = navTabSwitch
		u.prevURL = ""
		state := u.navStateLocked()
		title := u.windowTitleLocked()
		u.mu.Unlock()

		u.syncUIState(state)
		u.setWindowTitle(title)
		u.syncSettingsPanel(lang, mode, saveSettings)
		return state
	}

	state := u.NavState()
	u.syncUIState(state)
	u.syncSettingsPanel(lang, mode, saveSettings)
	return state
}

// NewTab opens a new tab at NewTabURL (DuckDuckGo Lite), switches to it, and navigates.
func (u *UI) NewTab() NavState {
	target := u.newTabURL()

	u.mu.Lock()
	prev := u.activeURLLocked()
	tab := u.tabs.Create(target)
	// Initialize the new tab immediately so it never inherits the previous tab's
	// URL or title before the first page load completes.
	tab.URL = target
	tab.Title = ""
	tab.SetTitle("", target)
	u.prevURL = prev
	u.navMode = navTabSwitch
	state := u.navStateLocked()
	title := u.windowTitleLocked()
	backend := u.backend
	u.mu.Unlock()

	veloDbg("ui: NewTab tab=%d url=%s", tab.ID, target)
	// ActivateTab ensures the Real-mode view itself; calling EnsureTab here too
	// would queue a duplicate LoadUri for the new tab.
	backend.ActivateTab(tab, true)
	u.syncUIStateWithForce(state, true)
	u.setWindowTitle(title)
	return state
}

// CloseTab closes the tab with the given ID (or the active tab if id <= 0).
// Closing the last tab replaces it with a fresh tab at NewTabURL.
func (u *UI) CloseTab(id int) NavState {
	fallback := u.newTabURL()

	u.mu.Lock()
	prevTab := u.tabs.Active()
	prevURL := u.activeURLLocked()
	targetID := id
	if targetID <= 0 && prevTab != nil {
		targetID = prevTab.ID
	}

	active, replaced, ok := u.tabs.Close(targetID, fallback)
	if !ok {
		state := u.navStateLocked()
		u.mu.Unlock()
		return state
	}

	needSwitch := replaced || prevTab == nil || prevTab.ID != active.ID
	if needSwitch {
		u.prevURL = prevURL
		u.navMode = navTabSwitch
	}
	state := u.navStateLocked()
	title := u.windowTitleLocked()
	backend := u.backend
	u.mu.Unlock()

	veloDbg("ui: CloseTab tab=%d", targetID)
	backend.CloseTab(targetID)
	if needSwitch {
		// ActivateTab ensures the Real-mode view itself; a separate EnsureTab
		// call would queue a duplicate LoadUri for the replacement tab.
		backend.ActivateTab(active, true)
		u.setWindowTitle(title)
	}
	u.syncUIState(state)
	return state
}

// SwitchTab activates the tab with the given ID.
// In Light mode it navigates the shared WebView and restores ScrollY;
// in Real mode it switches the live GtkStack child with zero reload.
func (u *UI) SwitchTab(id int) NavState {
	u.mu.Lock()
	curTab := u.tabs.Active()
	prevURL := u.activeURLLocked()

	tab, ok := u.tabs.Switch(id)
	if !ok {
		state := u.navStateLocked()
		u.mu.Unlock()
		return state
	}

	alreadyActive := curTab != nil && curTab.ID == tab.ID
	if !alreadyActive {
		u.prevURL = prevURL
		u.navMode = navTabSwitch
	}
	if isBlankURL(tab.URL) {
		tab.URL = u.cfg.HomeURL
	}
	if strings.TrimSpace(tab.Title) == "" {
		tab.SetTitle("", tab.URL)
	}
	state := u.navStateLocked()
	title := u.windowTitleLocked()
	backend := u.backend
	u.mu.Unlock()

	if !alreadyActive {
		u.syncUIStateWithForce(state, true)
		u.setWindowTitle(title)
		if inLiteMode(backend) {
			u.dispatchAsync(func() {
				backend.ActivateTab(tab, true)
			})
		} else {
			backend.ActivateTab(tab, true)
		}
		return state
	}
	u.syncUIStateWithForce(state, true)
	return state
}

// NextTab switches to the next tab, wrapping around to the first tab.
func (u *UI) NextTab() NavState {
	return u.cycleTab(true)
}

// PrevTab switches to the previous tab, wrapping around to the last tab.
func (u *UI) PrevTab() NavState {
	return u.cycleTab(false)
}

func (u *UI) cycleTab(forward bool) NavState {
	u.mu.Lock()
	curTab := u.tabs.Active()
	prevURL := u.activeURLLocked()

	var tab *Tab
	var ok bool
	if forward {
		tab, ok = u.tabs.SwitchNext()
	} else {
		tab, ok = u.tabs.SwitchPrev()
	}
	if !ok || tab == nil {
		state := u.navStateLocked()
		u.mu.Unlock()
		return state
	}

	sameTab := curTab != nil && curTab.ID == tab.ID
	if !sameTab {
		u.prevURL = prevURL
		u.navMode = navTabSwitch
	}
	if isBlankURL(tab.URL) {
		tab.URL = u.cfg.HomeURL
	}
	if strings.TrimSpace(tab.Title) == "" {
		tab.SetTitle("", tab.URL)
	}
	state := u.navStateLocked()
	title := u.windowTitleLocked()
	backend := u.backend
	u.mu.Unlock()

	if !sameTab {
		u.syncUIStateWithForce(state, true)
		u.setWindowTitle(title)
		if inLiteMode(backend) {
			u.dispatchAsync(func() {
				backend.ActivateTab(tab, true)
			})
		} else {
			backend.ActivateTab(tab, true)
		}
		return state
	}
	u.syncUIStateWithForce(state, true)
	return state
}

type asyncDispatcher interface {
	DispatchAsync(fn func())
}

func inLiteMode(backend TabBackend) bool {
	if backend == nil {
		return true
	}
	return NormalizeTabMode(backend.Mode()) == TabModeLight
}

func (u *UI) dispatchAsync(fn func()) {
	if fn == nil {
		return
	}
	u.mu.Lock()
	backend := u.backend
	u.mu.Unlock()
	if backend != nil {
		if dispatcher, ok := backend.(asyncDispatcher); ok {
			dispatcher.DispatchAsync(fn)
			return
		}
		if fallback, ok := backend.(interface{ NeedsAsyncFallback() bool }); ok && fallback.NeedsAsyncFallback() {
			go fn()
			return
		}
		backend.Dispatch(fn)
		return
	}
	go fn()
}

// Navigate resolves user input into a URL or DuckDuckGo Lite search and navigates the active tab.
func (u *UI) Navigate(raw string) NavState {
	u.mu.Lock()
	activeID := 0
	if t := u.tabs.Active(); t != nil {
		activeID = t.ID
	}
	u.mu.Unlock()
	return u.navigateTab(activeID, raw)
}

func (u *UI) navigateTab(tabID int, raw string) NavState {
	target := ResolveInput(raw, u.cfg)
	if target == "" {
		state := u.NavState()
		u.syncUIState(state)
		return state
	}

	u.mu.Lock()
	tab := u.tabOrActiveLocked(tabID)
	prev := tab.URL
	tab.PushUserHistory(target)
	tab.SetTitle("", target)
	u.prevURL = prev
	u.navMode = navNavigate
	state := u.navStateLocked()
	title := u.windowTitleLocked()
	backend := u.backend
	targetTabID := tab.ID
	u.mu.Unlock()

	veloDbg("ui: Navigate tab=%d url=%s", targetTabID, target)
	backend.Navigate(targetTabID, target)
	u.syncUIState(state)
	u.setWindowTitle(title)
	return state
}

// Back navigates one step back in the active tab's in-memory history.
func (u *UI) Back() NavState {
	u.mu.Lock()
	activeID := 0
	if t := u.tabs.Active(); t != nil {
		activeID = t.ID
	}
	u.mu.Unlock()
	return u.backTab(activeID)
}

func (u *UI) backTab(tabID int) NavState {
	u.mu.Lock()
	tab := u.tabOrActiveLocked(tabID)
	h := tab.ensureSimpleHistory()
	target, idx, ok := h.back()
	if !ok {
		// Stack empty or no stable entry: fall back to native WebKit history.
		h.markBack()
		state := u.navStateLocked()
		title := u.windowTitleLocked()
		backend := u.backend
		targetTabID := tab.ID
		u.mu.Unlock()

		veloDbg("ui: Back fallback nativo tab=%d", targetTabID)
		if stopper, ok := backend.(interface{ StopLoading(tabID int) }); ok {
			stopper.StopLoading(targetTabID)
		}
		backend.EvalTab(targetTabID, "window.history.back();")
		u.syncUIState(state)
		u.setWindowTitle(title)
		return state
	}

	prev := tab.URL
	if idx >= 0 && idx < len(tab.History) {
		tab.HistoryIndex = idx
		target = tab.History[idx]
	}
	if isBlankURL(target) {
		target = u.cfg.HomeURL
		if idx >= 0 && idx < len(h.entries) {
			h.entries[idx].URL = target
		}
		if idx >= 0 && idx < len(tab.History) {
			tab.History[idx] = target
		}
	}
	tab.URL = target
	tab.ScrollY = 0
	tab.SetTitle("", target)
	u.prevURL = prev
	u.navMode = navHistory
	state := u.navStateLocked()
	title := u.windowTitleLocked()
	backend := u.backend
	targetTabID := tab.ID
	u.mu.Unlock()

	veloDbg("ui: Back tab=%d target=%s historyIndex=%d", targetTabID, target, idx)
	// Stop any in-flight redirect before navigating to the stable entry.
	if stopper, ok := backend.(interface{ StopLoading(tabID int) }); ok {
		stopper.StopLoading(targetTabID)
	}
	backend.Navigate(targetTabID, target)
	u.syncUIState(state)
	u.setWindowTitle(title)
	return state
}

// Forward navigates one step forward in the active tab's in-memory history.
func (u *UI) Forward() NavState {
	u.mu.Lock()
	activeID := 0
	if t := u.tabs.Active(); t != nil {
		activeID = t.ID
	}
	u.mu.Unlock()
	return u.forwardTab(activeID)
}

func (u *UI) forwardTab(tabID int) NavState {
	u.mu.Lock()
	tab := u.tabOrActiveLocked(tabID)
	h := tab.ensureSimpleHistory()
	target, idx, ok := h.forward()
	if !ok {
		state := u.navStateLocked()
		u.mu.Unlock()
		u.syncUIState(state)
		return state
	}

	prev := tab.URL
	if idx >= 0 && idx < len(tab.History) {
		tab.HistoryIndex = idx
		target = tab.History[idx]
	}
	if isBlankURL(target) {
		target = u.cfg.HomeURL
		if idx >= 0 && idx < len(h.entries) {
			h.entries[idx].URL = target
		}
		if idx >= 0 && idx < len(tab.History) {
			tab.History[idx] = target
		}
	}
	tab.URL = target
	tab.ScrollY = 0
	tab.SetTitle("", target)
	u.prevURL = prev
	u.navMode = navHistory
	state := u.navStateLocked()
	title := u.windowTitleLocked()
	backend := u.backend
	targetTabID := tab.ID
	u.mu.Unlock()

	backend.Navigate(targetTabID, target)
	u.syncUIState(state)
	u.setWindowTitle(title)
	return state
}

// Reload reloads the active page and keeps the address bar and button states synchronized.
func (u *UI) Reload() NavState {
	u.mu.Lock()
	tab := u.ensureActiveTabLocked()
	state := u.navStateLocked()
	backend := u.backend
	tabID := tab.ID
	u.mu.Unlock()

	veloDbg("ui: Reload tab=%d url=%s", tabID, state.URL)
	backend.Reload(tabID, state.URL)
	u.syncUIState(state)
	return state
}

// Home navigates the active tab back to the configured starting page.
func (u *UI) Home() NavState {
	return u.Navigate(u.cfg.HomeURL)
}

// RecordScroll saves the active tab's vertical scroll offset in memory (used in Light mode).
func (u *UI) RecordScroll(scrollY int) {
	u.mu.Lock()
	tab := u.tabs.Active()
	if tab != nil {
		tab.SetScrollY(scrollY)
	}
	u.mu.Unlock()
}

func (u *UI) recordScrollForTab(tabID, scrollY int) {
	u.mu.Lock()
	if tab := u.tabs.ByID(tabID); tab != nil {
		tab.SetScrollY(scrollY)
	}
	u.mu.Unlock()
}

// RecordURL updates the active tab's in-memory history stack and current URL when the page loads
// or changes location (e.g., clicking links or redirects). It returns the updated NavState.
func (u *UI) RecordURL(pageURL string) NavState {
	trimmed := strings.TrimSpace(pageURL)
	if isBlankURL(trimmed) {
		return u.NavState()
	}

	u.mu.Lock()
	ignored := u.recordURLLocked(u.ensureActiveTabLocked(), trimmed, true)
	state := u.navStateLocked()
	u.mu.Unlock()

	// Always reassert the active tab URL on the topbar, even for ignored late events.
	if !ignored {
		u.syncUIState(state)
	} else {
		u.syncUIStateWithForce(state, true)
	}
	return state
}

func (u *UI) recordURLForTab(tabID int, pageURL string) NavState {
	trimmed := strings.TrimSpace(pageURL)
	if isBlankURL(trimmed) {
		return u.NavState()
	}

	u.mu.Lock()
	tab := u.tabs.ByID(tabID)
	if tab == nil {
		state := u.navStateLocked()
		u.mu.Unlock()
		return state
	}
	isActive := u.tabs.Active() != nil && u.tabs.Active().ID == tab.ID
	ignored := u.recordURLLocked(tab, trimmed, isActive)
	state := u.navStateLocked()
	tabState := u.tabNavStateLocked(tab)
	u.mu.Unlock()

	if !ignored {
		u.syncUIStateWithForce(state, isActive)
	} else if isActive {
		// Late events from the previous page must not leave the old URL in the topbar.
		u.syncUIStateWithForce(state, true)
	}
	return tabState
}

// UpdateTitle syncs the native window title, active tab title/URL, and Back/Forward state.
func (u *UI) UpdateTitle(pageTitle, pageURL string) NavState {
	return u.updateTitleForTab(0, pageTitle, pageURL)
}

func (u *UI) updateTitleForTab(tabID int, pageTitle, pageURL string) NavState {
	trimmedURL := strings.TrimSpace(pageURL)

	u.mu.Lock()
	var tab *Tab
	if tabID > 0 {
		tab = u.tabs.ByID(tabID)
		if tab == nil {
			state := u.navStateLocked()
			u.mu.Unlock()
			return state
		}
	} else {
		tab = u.ensureActiveTabLocked()
	}

	if isBlankURL(tab.URL) {
		tab.URL = u.cfg.HomeURL
	}
	if strings.TrimSpace(tab.Title) == "" {
		tab.SetTitle("", tab.URL)
	}
	if isBlankURL(tab.URL) {
		tab.URL = u.cfg.HomeURL
	}

	isActive := u.tabs.Active() != nil && u.tabs.Active().ID == tab.ID
	prevURL := tab.URL
	ignoredOutgoing := false
	if !isBlankURL(trimmedURL) {
		ignoredOutgoing = u.recordURLLocked(tab, trimmedURL, isActive)
	}
	urlChanged := prevURL != tab.URL
	if !ignoredOutgoing {
		tab.SetTitle(pageTitle, tab.URL)
	}
	state := u.navStateLocked()
	tabState := u.tabNavStateLocked(tab)
	title := u.windowTitleLocked()
	u.mu.Unlock()

	if isActive {
		u.setWindowTitle(title)
		if urlChanged || ignoredOutgoing {
			u.syncUIStateWithForce(state, true)
		} else {
			u.syncUIStateKeepURL(state)
		}
		return state
	}
	// Background tab title changed: refresh only the tab strip.
	u.syncUIStateKeepURL(state)
	return tabState
}

func (u *UI) handleTabMessage(tabID int, method string, argsJSON string) (interface{}, bool) {
	var rawArgs []json.RawMessage
	if argsJSON != "" {
		_ = json.Unmarshal([]byte(argsJSON), &rawArgs)
	}
	argString := func(idx int) string {
		if idx >= len(rawArgs) {
			return ""
		}
		var s string
		if err := json.Unmarshal(rawArgs[idx], &s); err != nil {
			return ""
		}
		return s
	}
	argInt := func(idx int) int {
		if idx >= len(rawArgs) {
			return 0
		}
		var n int
		if err := json.Unmarshal(rawArgs[idx], &n); err != nil {
			return 0
		}
		return n
	}
	argBool := func(idx int) bool {
		if idx >= len(rawArgs) {
			return false
		}
		var b bool
		if err := json.Unmarshal(rawArgs[idx], &b); err != nil {
			return false
		}
		return b
	}

	switch method {
	case "klyoNavigate":
		return u.navigateTab(tabID, argString(0)), true
	case "klyoBack":
		return u.backTab(tabID), true
	case "klyoForward":
		return u.forwardTab(tabID), true
	case "klyoReload":
		return u.Reload(), true
	case "klyoHome":
		return u.navigateTab(tabID, u.cfg.HomeURL), true
	case "klyoUpdateTitle":
		return u.updateTitleForTab(tabID, argString(0), argString(1)), true
	case "klyoRecordURL":
		return u.recordURLForTab(tabID, argString(0)), true
	case "klyoRecordScroll":
		u.recordScrollForTab(tabID, argInt(0))
		return nil, true
	case "klyoGetCurrentURL":
		return u.navStateForTab(tabID).URL, true
	case "klyoGetNavState":
		return u.navStateForTab(tabID), true
	case "klyoNewTab":
		return u.NewTab(), true
	case "klyoCloseTab":
		id := argInt(0)
		if id <= 0 {
			id = tabID
		}
		return u.CloseTab(id), true
	case "klyoSwitchTab":
		return u.SwitchTab(argInt(0)), true
	case "klyoNextTab":
		return u.NextTab(), true
	case "klyoPrevTab":
		return u.PrevTab(), true
	case "klyoSetSettings":
		return u.SetSettings(argString(0), argString(1), argBool(2)), true
	case "klyoSetSettingsOpen":
		u.SetSettingsOpen(argBool(0))
		return nil, true
	case "klyoFocusAddressBar":
		u.FocusAddressBar()
		return nil, true
	default:
		return nil, false
	}
}

func (u *UI) recordURLLocked(tab *Tab, trimmed string, isActive bool) (ignored bool) {
	// Short cooldown after Back: ignore a fast redirect back to the page we left.
	if tab.ensureSimpleHistory().isBackReRedirect(trimmed) {
		veloDbg("ui: Back re-redirect ignored tab=%d url=%s", tab.ID, trimmed)
		return true
	}
	if isActive && (u.navMode == navHistory || u.navMode == navNavigate || u.navMode == navTabSwitch) {
		// Ignore late events emitted by the outgoing page while transitioning.
		if u.prevURL != "" && !samePageURL(u.prevURL, tab.URL) && samePageURL(trimmed, u.prevURL) {
			return true
		}
		tab.ReplaceCurrent(trimmed)
		u.prevURL = ""
		u.navMode = navIdle
		return false
	}

	tab.PushHistory(trimmed)
	return false
}

func (u *UI) tabOrActiveLocked(tabID int) *Tab {
	if tabID > 0 {
		if t := u.tabs.ByID(tabID); t != nil {
			return t
		}
	}
	return u.ensureActiveTabLocked()
}

func (u *UI) ensureActiveTabLocked() *Tab {
	tab := u.tabs.Active()
	if tab != nil {
		return tab
	}
	return u.tabs.Create(u.newTabURL())
}

func (u *UI) activeURLLocked() string {
	tab := u.tabs.Active()
	if tab == nil || isBlankURL(tab.URL) {
		return u.cfg.HomeURL
	}
	return tab.URL
}

func (u *UI) windowTitleLocked() string {
	tab := u.tabs.Active()
	if tab == nil {
		return u.cfg.AppName
	}
	title := strings.TrimSpace(tab.Title)
	if title == "" {
		return u.cfg.AppName
	}
	return title + " — " + u.cfg.AppName
}

func (u *UI) navStateLocked() NavState {
	return u.tabNavStateLocked(u.tabs.Active())
}

func (u *UI) tabNavStateLocked(tab *Tab) NavState {
	cur := u.cfg.HomeURL
	activeID := 0
	scrollY := 0
	if tab != nil {
		activeID = tab.ID
		scrollY = tab.ScrollY
		if !isBlankURL(tab.URL) {
			cur = tab.URL
		}
	}
	return NavState{
		URL:          cur,
		CanBack:      tab.CanBack(),
		CanForward:   tab.CanForward(),
		ActiveTabID:  activeID,
		Tabs:         u.tabs.Summaries(),
		TabMode:      NormalizeTabMode(u.cfg.TabMode),
		Language:     NormalizeLanguage(u.cfg.Language),
		SaveSettings: u.cfg.SaveSettings,
		ScrollY:      scrollY,
	}
}

func (u *UI) navStateForTab(tabID int) NavState {
	u.mu.Lock()
	defer u.mu.Unlock()
	if tab := u.tabs.ByID(tabID); tab != nil {
		return u.tabNavStateLocked(tab)
	}
	return u.navStateLocked()
}

func (u *UI) newTabURL() string {
	if strings.TrimSpace(u.cfg.NewTabURL) != "" {
		return strings.TrimSpace(u.cfg.NewTabURL)
	}
	if strings.TrimSpace(u.cfg.HomeURL) != "" {
		return strings.TrimSpace(u.cfg.HomeURL)
	}
	return defaultNewTabURL
}

func (u *UI) setWindowTitle(title string) {
	u.mu.Lock()
	backend := u.backend
	u.mu.Unlock()
	backend.SetTitle(title)
}

func (u *UI) syncUIState(state NavState) {
	u.syncUIStateWithForce(state, true)
}

func (u *UI) syncUIStateKeepURL(state NavState) {
	u.syncUIStateWithForce(state, false)
}

func (u *UI) syncUIStateWithForce(state NavState, forceURL bool) {
	if isBlankURL(state.URL) {
		state.URL = u.cfg.HomeURL
	}
	b, _ := json.Marshal(state)
	force := "false"
	if forceURL {
		force = "true"
	}
	js := "if (typeof window.__veloSetNavState === 'function') { window.__veloSetNavState(" + string(b) + ", " + force + "); }"
	u.mu.Lock()
	backend := u.backend
	u.mu.Unlock()
	backend.EvalChrome(js)
	if state.ScrollY > 0 && NormalizeTabMode(state.TabMode) == TabModeLight {
		scrollJS := fmt.Sprintf("if (typeof window.__veloRestoreScroll === 'function') { window.__veloRestoreScroll(%d); }", state.ScrollY)
		backend.EvalActive(scrollJS)
	}
}

func quoteJSString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func isBlankURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	return trimmed == "" || strings.EqualFold(trimmed, "about:blank")
}

func samePageURL(a, b string) bool {
	na := normalizeHistoryURL(a)
	nb := normalizeHistoryURL(b)
	if na == nb {
		return na != ""
	}
	pa, errA := url.Parse(na)
	pb, errB := url.Parse(nb)
	if errA != nil || errB != nil {
		return false
	}
	if !strings.EqualFold(pa.Scheme, pb.Scheme) || !strings.EqualFold(pa.Host, pb.Host) {
		return false
	}
	if pa.RawQuery != pb.RawQuery || pa.Fragment != pb.Fragment {
		return false
	}
	return strings.TrimSuffix(pa.Path, "/") == strings.TrimSuffix(pb.Path, "/")
}

// ResolveInput decides whether raw address-bar text is a URL or a DuckDuckGo Lite search query.
func ResolveInput(raw string, cfg Config) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}

	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "file://") || strings.HasPrefix(lower, "about:") {
		if parsed, err := url.Parse(trimmed); err == nil && parsed.Scheme != "" {
			return trimmed
		}
	}

	// Treat dangerous schemes as plain search text rather than executing them.
	if strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "vbscript:") {
		return buildSearchURL(trimmed, cfg.SearchURLTemplate)
	}

	if looksLikeHostOrURL(trimmed) {
		if isLocalHost(trimmed) {
			return "http://" + trimmed
		}
		return "https://" + trimmed
	}

	return buildSearchURL(trimmed, cfg.SearchURLTemplate)
}

func buildSearchURL(query, tmpl string) string {
	if tmpl == "" {
		tmpl = defaultSearchURLTmpl
	}
	return fmt.Sprintf(tmpl, url.QueryEscape(query))
}

func looksLikeHostOrURL(input string) bool {
	if strings.ContainsAny(input, " \t\r\n") {
		return false
	}

	candidate := input
	if idx := strings.IndexAny(candidate, "/?#"); idx >= 0 {
		candidate = candidate[:idx]
	}
	if candidate == "" {
		return false
	}

	host := candidate
	if h, _, err := net.SplitHostPort(candidate); err == nil {
		host = h
	}

	if strings.EqualFold(host, "localhost") {
		return true
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		return true
	}

	// Must contain at least one dot and a non-empty ASCII alphabetic TLD (e.g. .com, .org, .pt).
	dot := strings.LastIndex(host, ".")
	if dot <= 0 || dot == len(host)-1 {
		return false
	}
	tld := host[dot+1:]
	if len(tld) < 2 {
		return false
	}
	for i := 0; i < len(tld); i++ {
		c := tld[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}

func isLocalHost(input string) bool {
	host := input
	if idx := strings.IndexAny(host, "/?#"); idx >= 0 {
		host = host[:idx]
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate()
	}
	return false
}

func extractChromeParts(doc string) (css, body string) {
	css = extractBetween(doc, "<style>", "</style>")
	body = extractBetween(doc, "<body>", "</body>")
	return strings.TrimSpace(css), strings.TrimSpace(body)
}

func extractBetween(src, startTag, endTag string) string {
	start := strings.Index(src, startTag)
	if start < 0 {
		return ""
	}
	rest := src[start+len(startTag):]
	end := strings.Index(rest, endTag)
	if end < 0 {
		return ""
	}
	return rest[:end]
}

// buildChromeScript runs inside the dedicated topbar WebView (GtkBox top slot on Linux).
// Because it is completely separate from page content, sites like YouTube can never hide it.
func buildChromeScript(cfg Config) string {
	homeJSON := quoteJSString(cfg.HomeURL)
	modeJSON := quoteJSString(NormalizeTabMode(cfg.TabMode))
	langJSON := quoteJSString(NormalizeLanguage(cfg.Language))

	return fmt.Sprintf(`(function () {
  const HOME_URL = %s;
  let currentTabMode = %s;
  let currentLang = %s;
  let currentSaveSettings = %t;
  let activeTabId = 0;
  let lastKnownURL = HOME_URL;
  let lastTabsSignature = "";
  let lastRenderedActiveId = -1;
  let settingsOpen = false;
  let lastNavState = null;

  const I18N = {
    pt: {
      tabsAria: "Separadores",
      newTabTitle: "Nova tab (Ctrl+T)",
      newTabAria: "Nova tab",
      closeTabTitle: "Fechar tab (Ctrl+W)",
      closeTabAria: "Fechar tab",
      defaultTabTitle: "Nova tab",
      back: "Voltar",
      forward: "Avançar",
      reload: "Recarregar (Ctrl+R)",
      reloadAria: "Recarregar",
      urlPlaceholder: "Pesquisar no DuckDuckGo Lite ou introduzir URL... (Ctrl+L)",
      urlAria: "Barra de endereço",
      homeTitle: "Página inicial (DuckDuckGo Lite)",
      homeAria: "Ir para página inicial",
      settings: "Definições",
      closeSettings: "Fechar (Esc)",
      closeSettingsAria: "Fechar definições",
      tabModeLabel: "Modo de separadores",
      modeLight: "Leve",
      modeReal: "Real",
      hintLight: "Uma única WebView partilhada com separadores em memória e restauro de scroll. Consumo mínimo de RAM.",
      hintReal: "WebKitWebView independente por separador (GtkStack): preserva DOM, JS, vídeos, formulários e scroll vivos.",
      langLabel: "Idioma",
      saveLabel: "Incluir persistência JSON ao guardar",
      saveChanges: "Fechar",
      footer: "Sem telemetria · Histórico apenas em memória",
      realToLightWarning: "As outras tabs abertas serão recarregadas. A tab atualmente selecionada não será recarregada. Continuar?"
    },
    en: {
      tabsAria: "Tabs",
      newTabTitle: "New tab (Ctrl+T)",
      newTabAria: "New tab",
      closeTabTitle: "Close tab (Ctrl+W)",
      closeTabAria: "Close tab",
      defaultTabTitle: "New tab",
      back: "Back",
      forward: "Forward",
      reload: "Reload (Ctrl+R)",
      reloadAria: "Reload",
      urlPlaceholder: "Search DuckDuckGo Lite or enter URL... (Ctrl+L)",
      urlAria: "Address bar",
      homeTitle: "Home (DuckDuckGo Lite)",
      homeAria: "Go to home page",
      settings: "Settings",
      closeSettings: "Close (Esc)",
      closeSettingsAria: "Close settings",
      tabModeLabel: "Tab Mode",
      modeLight: "Light",
      modeReal: "Real",
      hintLight: "Single shared WebView with in-memory tabs and scroll restore. Minimal RAM usage.",
      hintReal: "Independent WebKitWebView per tab (GtkStack): keeps DOM, JS, videos, forms, and scroll alive.",
      langLabel: "Language",
      saveLabel: "Include JSON persistence when saving",
      saveChanges: "Close",
      footer: "No telemetry · In-memory history only",
      realToLightWarning: "Other open tabs will be reloaded. The currently selected tab will not be reloaded. Continue?"
    }
  };

  let inputEl, backBtn, forwardBtn, reloadBtn, homeBtn, newTabBtn, tabsEl;
  let tabListEl, tabScrollLeftBtn, tabScrollRightBtn, settingsBtn, settingsModal, settingsBackdrop, settingsCloseBtn;
  let settingsTitleEl, tabModeLabelEl, modeLightBtn, modeRealBtn, modeHintEl;
  let langLabelEl, langPtBtn, langEnBtn, saveLabelEl, saveSettingsCheckbox, footerEl;
  let closeSettingsBtn, nativeSettings = false, lastNativeSettingsOpen = false;

  function t(key) {
    const dict = I18N[currentLang] || I18N.pt;
    return dict[key] || I18N.pt[key] || key;
  }

  function isBlank(u) {
    return !u || typeof u !== "string" || !u.trim() || u.trim().toLowerCase() === "about:blank";
  }

  function setAddressBar(url, force) {
    if (!isBlank(url)) {
      lastKnownURL = url;
    }
    if (!inputEl) return;
    if (!force && document.activeElement === inputEl) return;
    inputEl.value = isBlank(url) ? lastKnownURL : url;
  }

  function applyNavButtons(canBack, canForward) {
    if (backBtn) {
      backBtn.disabled = !canBack;
      backBtn.setAttribute("aria-disabled", canBack ? "false" : "true");
    }
    if (forwardBtn) {
      forwardBtn.disabled = !canForward;
      forwardBtn.setAttribute("aria-disabled", canForward ? "false" : "true");
    }
  }

  function applyLanguage(lang) {
    currentLang = lang === "en" ? "en" : "pt";
    document.documentElement.lang = currentLang;

    if (tabsEl) tabsEl.setAttribute("aria-label", t("tabsAria"));
    if (newTabBtn) {
      newTabBtn.title = t("newTabTitle");
      newTabBtn.setAttribute("aria-label", t("newTabAria"));
    }
    if (backBtn) {
      backBtn.title = t("back");
      backBtn.setAttribute("aria-label", t("back"));
    }
    if (forwardBtn) {
      forwardBtn.title = t("forward");
      forwardBtn.setAttribute("aria-label", t("forward"));
    }
    if (reloadBtn) {
      reloadBtn.title = t("reload");
      reloadBtn.setAttribute("aria-label", t("reloadAria"));
    }
    if (inputEl) {
      inputEl.placeholder = t("urlPlaceholder");
      inputEl.setAttribute("aria-label", t("urlAria"));
    }
    if (homeBtn) {
      homeBtn.title = t("homeTitle");
      homeBtn.setAttribute("aria-label", t("homeAria"));
    }
    if (settingsBtn) {
      settingsBtn.title = t("settings");
      settingsBtn.setAttribute("aria-label", t("settings"));
    }
    if (settingsModal) settingsModal.setAttribute("aria-label", t("settings"));
    if (settingsTitleEl) settingsTitleEl.textContent = t("settings");
    if (settingsCloseBtn) {
      settingsCloseBtn.title = t("closeSettings");
      settingsCloseBtn.setAttribute("aria-label", t("closeSettingsAria"));
    }
    if (tabModeLabelEl) tabModeLabelEl.textContent = t("tabModeLabel");
    if (modeLightBtn) modeLightBtn.textContent = t("modeLight");
    if (modeRealBtn) modeRealBtn.textContent = t("modeReal");
    if (modeHintEl) modeHintEl.textContent = currentTabMode === "real" ? t("hintReal") : t("hintLight");
    if (langLabelEl) langLabelEl.textContent = t("langLabel");
    if (saveLabelEl) saveLabelEl.textContent = t("saveLabel");
    if (closeSettingsBtn) closeSettingsBtn.textContent = t("closeSettings");
    if (footerEl) footerEl.textContent = t("footer");
    if (langPtBtn) {
      langPtBtn.classList.toggle("is-selected", currentLang === "pt");
      langPtBtn.setAttribute("aria-pressed", currentLang === "pt" ? "true" : "false");
    }
    if (langEnBtn) {
      langEnBtn.classList.toggle("is-selected", currentLang === "en");
      langEnBtn.setAttribute("aria-pressed", currentLang === "en" ? "true" : "false");
    }
  }

  function applySettingsUI(tabMode, lang, saveSettings) {
    currentTabMode = tabMode === "real" ? "real" : "light";
    currentSaveSettings = Boolean(saveSettings);
    applyLanguage(lang || currentLang);

    if (modeLightBtn) {
      modeLightBtn.classList.toggle("is-selected", currentTabMode === "light");
      modeLightBtn.setAttribute("aria-pressed", currentTabMode === "light" ? "true" : "false");
    }
    if (modeRealBtn) {
      modeRealBtn.classList.toggle("is-selected", currentTabMode === "real");
      modeRealBtn.setAttribute("aria-pressed", currentTabMode === "real" ? "true" : "false");
    }
    if (saveSettingsCheckbox) {
      saveSettingsCheckbox.checked = currentSaveSettings;
    }
  }

  function setSettingsOpen(open, fromNative) {
    settingsOpen = Boolean(open);
    const showHtml = settingsOpen && !nativeSettings;
    if (settingsModal) settingsModal.hidden = !showHtml;
    if (settingsBackdrop) settingsBackdrop.hidden = !showHtml;
    if (settingsBtn) {
      settingsBtn.classList.toggle("is-open", settingsOpen);
      settingsBtn.setAttribute("aria-expanded", settingsOpen ? "true" : "false");
    }
    if (fromNative) {
      lastNativeSettingsOpen = settingsOpen;
      return;
    }
    if (typeof window.klyoSetSettingsOpen !== "function") return;
    if (nativeSettings) {
      if (settingsOpen === lastNativeSettingsOpen) return;
      lastNativeSettingsOpen = settingsOpen;
    }
    window.klyoSetSettingsOpen(settingsOpen);
  }

  function updateSettings(tabMode, lang, saveSettings) {
    const nextMode = tabMode === "real" ? "real" : "light";
    if (nextMode === "light" && currentTabMode === "real" && !nativeSettings) {
      if (typeof window.confirm === "function" && !window.confirm(t("realToLightWarning"))) {
        return;
      }
    }
    applySettingsUI(tabMode, lang, saveSettings);
    if (typeof window.klyoSetSettings !== "function") return;
    Promise.resolve(window.klyoSetSettings(currentTabMode, currentLang, currentSaveSettings)).then(function (state) {
      setNavState(state, false);
    }).catch(function () {});
  }

  function scrollTabsTo(left, smooth) {
    if (!tabListEl) return;
    const max = Math.max(0, tabListEl.scrollWidth - tabListEl.clientWidth);
    const target = Math.max(0, Math.min(max, Math.round(left)));
    if (smooth && typeof tabListEl.scrollTo === "function") {
      try {
        tabListEl.scrollTo({ left: target, behavior: "smooth" });
        updateTabScrollButtons();
        return;
      } catch (err) {}
    }
    tabListEl.scrollLeft = target;
    updateTabScrollButtons();
  }

  function scrollTabIntoView(el, smooth) {
    if (!tabListEl || !el) return;
    const listRect = tabListEl.getBoundingClientRect();
    const elRect = el.getBoundingClientRect();
    let target = tabListEl.scrollLeft;
    if (elRect.left < listRect.left) {
      target = tabListEl.scrollLeft - (listRect.left - elRect.left) - 4;
    } else if (elRect.right > listRect.right) {
      target = tabListEl.scrollLeft + (elRect.right - listRect.right) + 4;
    } else {
      return;
    }
    scrollTabsTo(target, smooth);
  }

  function scrollTabsByStep(dir) {
    if (!tabListEl) return;
    const visible = Math.round(tabListEl.clientWidth * 0.8);
    const step = Math.min(240, Math.max(180, visible));
    scrollTabsTo(tabListEl.scrollLeft + dir * step, true);
  }

  function updateTabScrollButtons() {
    if (!tabListEl) return;
    const max = Math.max(0, tabListEl.scrollWidth - tabListEl.clientWidth);
    const overflow = max > 1;
    const left = Math.round(tabListEl.scrollLeft);
    if (tabScrollLeftBtn) {
      tabScrollLeftBtn.hidden = !overflow;
      tabScrollLeftBtn.disabled = !overflow || left <= 1;
    }
    if (tabScrollRightBtn) {
      tabScrollRightBtn.hidden = !overflow;
      tabScrollRightBtn.disabled = !overflow || left >= max - 1;
    }
  }

  function renderTabs(tabs) {
    if (!tabListEl || !Array.isArray(tabs)) return;
    const sig = currentLang + "|" + tabs.map(function (tab) {
      return tab.id + ":" + (tab.active ? "1" : "0") + ":" + (tab.title || "") + ":" + (tab.url || "");
    }).join("\x1f");
    if (sig === lastTabsSignature) return;
    lastTabsSignature = sig;

    const prevScrollLeft = tabListEl.scrollLeft;
    const prevActiveId = lastRenderedActiveId;
    const keepScroll = activeTabId === prevActiveId;

    while (tabListEl.firstChild) {
      tabListEl.removeChild(tabListEl.firstChild);
    }

    let activeEl = null;
    tabs.forEach(function (tab) {
      const btn = document.createElement("div");
      btn.className = "velo-tab" + (tab.active ? " is-active" : "");
      btn.setAttribute("role", "tab");
      btn.setAttribute("aria-selected", tab.active ? "true" : "false");
      btn.setAttribute("tabindex", "0");
      btn.title = tab.title || tab.url || "";

      const titleEl = document.createElement("span");
      titleEl.className = "velo-tab-title";
      titleEl.textContent = tab.title || t("defaultTabTitle");
      btn.appendChild(titleEl);

      const closeBtn = document.createElement("button");
      closeBtn.type = "button";
      closeBtn.className = "velo-tab-close";
      closeBtn.setAttribute("aria-label", t("closeTabAria"));
      closeBtn.title = t("closeTabTitle");
      closeBtn.textContent = "\u00d7";
      closeBtn.addEventListener("click", function (e) {
        e.preventDefault();
        e.stopPropagation();
        if (typeof window.klyoCloseTab === "function") {
          Promise.resolve(window.klyoCloseTab(tab.id)).then(function (s) { setNavState(s, true); });
        }
      });
      btn.appendChild(closeBtn);

      btn.addEventListener("click", function (e) {
        e.preventDefault();
        e.stopPropagation();
        switchTabLocal(tab.id);
        if (typeof window.klyoSwitchTab === "function") {
          Promise.resolve(window.klyoSwitchTab(tab.id)).then(function (s) { setNavState(s, true); });
        }
      });
      btn.addEventListener("keydown", function (e) {
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          e.stopPropagation();
          switchTabLocal(tab.id);
          if (typeof window.klyoSwitchTab === "function") {
            Promise.resolve(window.klyoSwitchTab(tab.id)).then(function (s) { setNavState(s, true); });
          }
        }
      });

      tabListEl.appendChild(btn);
      if (tab.active) activeEl = btn;
    });

    tabListEl.scrollLeft = prevScrollLeft;
    lastRenderedActiveId = activeTabId;
    if (activeEl && activeTabId !== prevActiveId) {
      scrollTabIntoView(activeEl, true);
    } else if (keepScroll && typeof window.requestAnimationFrame === "function") {
      window.requestAnimationFrame(function () {
        if (activeTabId === prevActiveId) tabListEl.scrollLeft = prevScrollLeft;
        updateTabScrollButtons();
      });
    }
    updateTabScrollButtons();
    if (typeof window.requestAnimationFrame === "function") {
      window.requestAnimationFrame(updateTabScrollButtons);
    }
  }

  function optimisticState() {
    if (!Array.isArray(lastNavState.tabs)) return null;
    return lastNavState;
  }

  function switchTabLocal(id) {
    const base = optimisticState();
    if (!base) return false;
    const tabs = base.tabs.map(function (tab) {
      return {
        id: tab.id,
        title: tab.title || t("defaultTabTitle"),
        url: tab.url || HOME_URL,
        active: tab.id === id
      };
    });
    let target = null;
    tabs.forEach(function (tab) { if (tab.active) target = tab; });
    if (!target) return false;
    const next = {
      url: target.url || HOME_URL,
      canBack: false,
      canForward: false,
      activeTabId: target.id,
      tabs: tabs,
      tabMode: base.tabMode,
      language: base.language,
      saveSettings: base.saveSettings,
      scrollY: 0
    };
    setNavState(next, true);
    return true;
  }

  function setNavState(state, forceURL) {
    if (!state || typeof state !== "object") return;
    const previousKnownURL = lastKnownURL;
    lastNavState = state;
    if (typeof state.activeTabId === "number") activeTabId = state.activeTabId;
    if (Array.isArray(state.tabs)) {
      state.tabs.forEach(function (tab) {
        if (tab && tab.active && !isBlank(tab.url)) {
          lastKnownURL = tab.url;
        }
      });
    }
    if (typeof state.tabMode === "string" || typeof state.language === "string" || typeof state.saveSettings === "boolean") {
      applySettingsUI(
        state.tabMode || currentTabMode,
        state.language || currentLang,
        typeof state.saveSettings === "boolean" ? state.saveSettings : currentSaveSettings
      );
    }
    if (typeof state.canBack === "boolean" || typeof state.canForward === "boolean") {
      applyNavButtons(Boolean(state.canBack), Boolean(state.canForward));
    }
    if (Array.isArray(state.tabs)) renderTabs(state.tabs);
    if (!isBlank(state.url)) {
      const urlChanged = state.url !== previousKnownURL;
      setAddressBar(state.url, forceURL || urlChanged);
    } else if (forceURL) {
      setAddressBar(lastKnownURL, true);
    }
  }

  window.__veloSetNavState = setNavState;
  window.__veloApplyNativeSettings = function (open) {
    nativeSettings = true;
    setSettingsOpen(Boolean(open), true);
  };
  window.__veloFocusAddressBar = function () {
    setSettingsOpen(false);
    if (inputEl) {
      inputEl.focus();
      inputEl.select();
    }
  };

  function handleKeyDown(e) {
    const mod = e.ctrlKey || e.metaKey;
    const key = (e.key || "").toLowerCase();

    if (e.ctrlKey && !e.altKey && key === "tab") {
      e.preventDefault();
      e.stopPropagation();
      const base = optimisticState();
      if (base && Array.isArray(base.tabs) && base.tabs.length > 1) {
        let idx = base.tabs.findIndex(function (tab) { return tab.active; });
        if (idx < 0) idx = 0;
        const nextIdx = e.shiftKey
          ? (idx - 1 + base.tabs.length) %% base.tabs.length
          : (idx + 1) %% base.tabs.length;
        switchTabLocal(base.tabs[nextIdx].id);
      }
      const fn = e.shiftKey ? window.klyoPrevTab : window.klyoNextTab;
      if (typeof fn === "function") Promise.resolve(fn()).then(function (s) { setNavState(s, true); });
      return;
    }
    if (mod && !e.altKey && !e.shiftKey && key === "t") {
      e.preventDefault();
      e.stopPropagation();
      if (typeof window.klyoNewTab === "function") Promise.resolve(window.klyoNewTab()).then(function (s) { setNavState(s, true); });
      return;
    }
    if (mod && !e.altKey && !e.shiftKey && key === "w") {
      e.preventDefault();
      e.stopPropagation();
      if (typeof window.klyoCloseTab === "function") Promise.resolve(window.klyoCloseTab(activeTabId)).then(function (s) { setNavState(s, true); });
      return;
    }
    if (mod && !e.altKey && key === "l") {
      e.preventDefault();
      e.stopPropagation();
      window.__veloFocusAddressBar();
      return;
    }
    if (mod && !e.altKey && key === "r") {
      e.preventDefault();
      e.stopPropagation();
      if (typeof window.klyoReload === "function") window.klyoReload();
      return;
    }
    if (e.altKey && !e.ctrlKey && !e.metaKey && !e.shiftKey && key === "arrowleft") {
      e.preventDefault();
      e.stopPropagation();
      if (typeof window.klyoBack === "function") Promise.resolve(window.klyoBack()).then(function (s) { setNavState(s, true); });
      return;
    }
    if (e.key === "Escape") {
      if (settingsOpen) {
        e.preventDefault();
        e.stopPropagation();
        setSettingsOpen(false);
        return;
      }
      if (inputEl && document.activeElement === inputEl) {
        e.preventDefault();
        e.stopPropagation();
        setAddressBar(lastKnownURL, true);
        inputEl.blur();
      }
    }
  }

  function init() {
    if (!document.getElementById("velo-tabstrip-layout-fix")) {
      const style = document.createElement("style");
      style.id = "velo-tabstrip-layout-fix";
      style.textContent = [
        "#velo-tabs { display: flex !important; align-items: flex-end !important; justify-content: flex-start !important; gap: 0 !important; width: 100%% !important; height: 30px !important; padding: 4px 8px 0 8px !important; background: var(--velo-tabstrip-bg) !important; border-bottom: 1px solid var(--velo-border) !important; overflow: hidden !important; box-sizing: border-box !important; }",
        "#velo-tab-list { display: inline-flex !important; align-items: flex-end !important; gap: 2px !important; flex: 0 1 auto !important; width: fit-content !important; max-width: none !important; min-width: 0 !important; margin: 0 !important; overflow-x: auto !important; overflow-y: hidden !important; scrollbar-width: none !important; }",
        ".velo-tabscroll { flex: 0 0 auto !important; display: inline-flex !important; align-items: center !important; justify-content: center !important; width: 20px !important; height: 24px !important; margin: 0 1px 1px 1px !important; padding: 0 !important; border: 0 !important; border-radius: 5px !important; background: transparent !important; color: var(--velo-muted) !important; font-family: inherit !important; font-size: 12px !important; line-height: 1 !important; cursor: pointer !important; opacity: 0.75 !important; transition: background-color 120ms ease, color 120ms ease, opacity 120ms ease !important; }",
        ".velo-tabscroll:hover:not(:disabled) { background: var(--velo-hover) !important; color: var(--velo-text) !important; opacity: 1 !important; }",
        ".velo-tabscroll:active:not(:disabled) { background: var(--velo-active) !important; }",
        ".velo-tabscroll:disabled { opacity: 0.3 !important; cursor: default !important; pointer-events: none !important; }",
        ".velo-tabscroll[hidden] { display: none !important; }",
        "#velo-tab-list::-webkit-scrollbar { display: none !important; }",
        ".velo-tab { flex: 0 0 150px !important; width: 150px !important; min-width: 150px !important; max-width: 150px !important; margin-right: 0 !important; }",
        ".velo-tab-title { flex: 1 1 auto !important; min-width: 0 !important; overflow: hidden !important; text-overflow: ellipsis !important; white-space: nowrap !important; }",
        "#velo-new-tab { flex: 0 0 auto !important; margin-left: 2px !important; margin-right: 0 !important; overflow: hidden !important; display: inline-flex !important; align-items: center !important; justify-content: center !important; width: 24px !important; height: 24px !important; margin-bottom: 1px !important; padding: 0 !important; border: 0 !important; border-radius: 6px !important; background: transparent !important; color: var(--velo-muted) !important; font-family: inherit !important; font-size: 16px !important; font-weight: 400 !important; line-height: 1 !important; cursor: pointer !important; transition: background-color 120ms ease, color 120ms ease !important; }"
      ].join("\n");
      (document.head || document.documentElement).appendChild(style);
    }
    tabsEl = document.getElementById("velo-tabs");
    tabListEl = document.getElementById("velo-tab-list");
    tabScrollLeftBtn = document.getElementById("velo-tab-scroll-left");
    tabScrollRightBtn = document.getElementById("velo-tab-scroll-right");
    newTabBtn = document.getElementById("velo-new-tab");
    function handleTabWheel(e) {
      if (!tabListEl || tabListEl.scrollWidth <= tabListEl.clientWidth) return;
      const dx = e.deltaX || 0;
      const dy = e.deltaY || 0;
      const delta = Math.abs(dx) > Math.abs(dy) ? dx : dy;
      if (!delta) return;
      const scale = e.deltaMode === 1 ? 16 : 1;
      const before = tabListEl.scrollLeft;
      tabListEl.scrollLeft += delta * scale;
      if (tabListEl.scrollLeft !== before) e.preventDefault();
    }
    if (tabsEl) tabsEl.addEventListener("wheel", handleTabWheel, { passive: false });
    if (tabListEl) tabListEl.addEventListener("scroll", updateTabScrollButtons, { passive: true });
    if (tabScrollLeftBtn) tabScrollLeftBtn.addEventListener("click", function () { scrollTabsByStep(-1); });
    if (tabScrollRightBtn) tabScrollRightBtn.addEventListener("click", function () { scrollTabsByStep(1); });
    window.addEventListener("resize", updateTabScrollButtons);
    updateTabScrollButtons();
    backBtn = document.getElementById("velo-back");
    forwardBtn = document.getElementById("velo-forward");
    reloadBtn = document.getElementById("velo-reload");
    inputEl = document.getElementById("velo-url");
    homeBtn = document.getElementById("velo-home");
    settingsBtn = document.getElementById("velo-settings-btn");
    settingsModal = document.getElementById("velo-settings-modal");
    settingsBackdrop = document.getElementById("velo-settings-backdrop");
    settingsCloseBtn = document.getElementById("velo-settings-close");
    settingsTitleEl = document.getElementById("velo-settings-title");
    tabModeLabelEl = document.getElementById("velo-label-tabmode");
    modeLightBtn = document.getElementById("velo-mode-light");
    modeRealBtn = document.getElementById("velo-mode-real");
    modeHintEl = document.getElementById("velo-mode-hint");
    langLabelEl = document.getElementById("velo-label-lang");
    langPtBtn = document.getElementById("velo-lang-pt");
    langEnBtn = document.getElementById("velo-lang-en");
    saveLabelEl = document.getElementById("velo-label-save");
    saveSettingsCheckbox = document.getElementById("velo-save-settings");
    footerEl = document.getElementById("velo-modal-footer");
    closeSettingsBtn = document.getElementById("velo-save-changes");
    const formEl = document.getElementById("velo-form");

    applyNavButtons(false, false);
    applySettingsUI(currentTabMode, currentLang, currentSaveSettings);
    setSettingsOpen(false);

    if (newTabBtn) {
      newTabBtn.addEventListener("click", function () {
        if (typeof window.klyoNewTab === "function") Promise.resolve(window.klyoNewTab()).then(function (s) { setNavState(s, true); });
      });
    }
    if (formEl && inputEl) {
      formEl.addEventListener("submit", function (e) {
        e.preventDefault();
        const raw = inputEl.value.trim();
        if (!raw) {
          setAddressBar(lastKnownURL, true);
          inputEl.blur();
          return;
        }
        inputEl.blur();
        if (typeof window.klyoNavigate === "function") {
          Promise.resolve(window.klyoNavigate(raw)).then(function (s) { setNavState(s, true); });
        }
      });
      inputEl.addEventListener("focus", function () {
        setTimeout(function () { if (document.activeElement === inputEl) inputEl.select(); }, 0);
      });
    }
    if (backBtn) {
      backBtn.addEventListener("click", function () {
        if (backBtn.disabled) return;
        if (typeof window.klyoBack === "function") Promise.resolve(window.klyoBack()).then(function (s) { setNavState(s, true); });
      });
    }
    if (forwardBtn) {
      forwardBtn.addEventListener("click", function () {
        if (forwardBtn.disabled) return;
        if (typeof window.klyoForward === "function") Promise.resolve(window.klyoForward()).then(function (s) { setNavState(s, true); });
      });
    }
    if (reloadBtn) {
      reloadBtn.addEventListener("click", function () {
        if (typeof window.klyoReload === "function") Promise.resolve(window.klyoReload()).then(function (s) { setNavState(s, true); });
      });
    }
    if (homeBtn) {
      homeBtn.addEventListener("click", function () {
        // Show the home URL immediately, then confirm with the backend state.
        setAddressBar(HOME_URL, true);
        if (typeof window.klyoHome === "function") Promise.resolve(window.klyoHome()).then(function (s) { setNavState(s, true); });
      });
    }
    if (settingsBtn) {
      settingsBtn.addEventListener("click", function () {
        setSettingsOpen(!settingsOpen);
      });
    }
    if (settingsCloseBtn) settingsCloseBtn.addEventListener("click", function () { setSettingsOpen(false); });
    if (settingsBackdrop) settingsBackdrop.addEventListener("click", function () { setSettingsOpen(false); });
    document.addEventListener("mousedown", function (e) {
      if (!settingsOpen || nativeSettings) return;
      if (settingsModal && settingsModal.contains(e.target)) return;
      if (settingsBtn && settingsBtn.contains(e.target)) return;
      setSettingsOpen(false);
    }, true);
    if (closeSettingsBtn) closeSettingsBtn.addEventListener("click", function () { setSettingsOpen(false); });
    if (modeLightBtn) modeLightBtn.addEventListener("click", function () { updateSettings("light", currentLang, currentSaveSettings); });
    if (modeRealBtn) modeRealBtn.addEventListener("click", function () { updateSettings("real", currentLang, currentSaveSettings); });
    if (langPtBtn) langPtBtn.addEventListener("click", function () { updateSettings(currentTabMode, "pt", currentSaveSettings); });
    if (langEnBtn) langEnBtn.addEventListener("click", function () { updateSettings(currentTabMode, "en", currentSaveSettings); });
    if (saveSettingsCheckbox) {
      saveSettingsCheckbox.addEventListener("change", function () {
        updateSettings(currentTabMode, currentLang, saveSettingsCheckbox.checked);
      });
    }

    if (typeof window.klyoGetNavState === "function") {
      Promise.resolve(window.klyoGetNavState()).then(function (s) { setNavState(s, true); });
    }
  }

  window.addEventListener("keydown", handleKeyDown, true);
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", init);
  } else {
    init();
  }
})();`, homeJSON, modeJSON, langJSON, cfg.SaveSettings)
}

// buildContentInitScript runs inside content WebViews (never injecting any DOM overlay,
// so pages like YouTube render cleanly in the GtkBox viewport below the topbar).
func buildContentInitScript(cfg Config) string {
	_ = cfg
	return `(function () {
  if (window.self !== window.top) return;

  let scrollTimer = null;

  function isBlank(u) {
    return !u || typeof u !== "string" || !u.trim() || u.trim().toLowerCase() === "about:blank";
  }

  function reportURL() {
    const href = window.location.href || "";
    if (isBlank(href)) return;
    if (typeof window.klyoRecordURL === "function") {
      window.klyoRecordURL(href);
    }
  }

  function reportTitle() {
    if (typeof window.klyoUpdateTitle === "function") {
      window.klyoUpdateTitle(document.title || "", window.location.href || "");
    }
  }

  function flushScroll() {
    if (typeof window.klyoRecordScroll === "function") {
      window.klyoRecordScroll(Math.round(window.scrollY || 0));
    }
  }

  window.__veloRestoreScroll = function (y) {
    const target = Number(y || 0);
    if (target <= 0) return;
    setTimeout(function () {
      window.scrollTo(0, target);
    }, 30);
  };

  function handleKeyDown(e) {
    const mod = e.ctrlKey || e.metaKey;
    const key = (e.key || "").toLowerCase();

    if (e.ctrlKey && !e.altKey && key === "tab") {
      e.preventDefault();
      e.stopPropagation();
      flushScroll();
      if (e.shiftKey) {
        if (typeof window.klyoPrevTab === "function") window.klyoPrevTab();
      } else {
        if (typeof window.klyoNextTab === "function") window.klyoNextTab();
      }
      return;
    }
    if (mod && !e.altKey && !e.shiftKey && key === "t") {
      e.preventDefault();
      e.stopPropagation();
      flushScroll();
      if (typeof window.klyoNewTab === "function") window.klyoNewTab();
      return;
    }
    if (mod && !e.altKey && !e.shiftKey && key === "w") {
      e.preventDefault();
      e.stopPropagation();
      flushScroll();
      if (typeof window.klyoCloseTab === "function") window.klyoCloseTab(0);
      return;
    }
    if (mod && !e.altKey && key === "l") {
      e.preventDefault();
      e.stopPropagation();
      if (typeof window.klyoFocusAddressBar === "function") window.klyoFocusAddressBar();
      return;
    }
    if (mod && !e.altKey && key === "r") {
      e.preventDefault();
      e.stopPropagation();
      if (typeof window.klyoReload === "function") {
        window.klyoReload();
      } else {
        window.location.reload();
      }
      return;
    }
    if (e.altKey && !e.ctrlKey && !e.metaKey && !e.shiftKey && key === "arrowleft") {
      e.preventDefault();
      e.stopPropagation();
      flushScroll();
      if (typeof window.klyoBack === "function") window.klyoBack();
      return;
    }
    if (e.key === "Escape") {
      if (typeof window.klyoSetSettingsOpen === "function") {
        window.klyoSetSettingsOpen(false);
      }
      window.stop();
    }
  }

  ["pushState", "replaceState"].forEach(function (method) {
    const orig = window.history && window.history[method];
    if (typeof orig !== "function") return;
    window.history[method] = function () {
      const res = orig.apply(this, arguments);
      setTimeout(function () {
        reportURL();
        reportTitle();
      }, 0);
      return res;
    };
  });

  window.addEventListener("keydown", handleKeyDown, true);
  window.addEventListener("scroll", function () {
    if (scrollTimer) clearTimeout(scrollTimer);
    scrollTimer = setTimeout(flushScroll, 250);
  }, { passive: true });
  window.addEventListener("pagehide", flushScroll);
  window.addEventListener("popstate", function () { reportURL(); reportTitle(); });
  window.addEventListener("hashchange", function () { reportURL(); reportTitle(); });
  window.addEventListener("pageshow", function () { reportURL(); reportTitle(); });
  window.addEventListener("load", function () { reportURL(); reportTitle(); });
  document.addEventListener("DOMContentLoaded", function () {
    reportURL();
    reportTitle();
    const head = document.querySelector("head");
    if (head) {
      new MutationObserver(function () { reportTitle(); }).observe(head, {
        childList: true,
        subtree: true,
        characterData: true
      });
    }
  });
})();`
}
