//go:build linux && cgo

package main

/*
#cgo linux pkg-config: gtk+-3.0 webkit2gtk-4.1
#include <gtk/gtk.h>
#include <webkit2/webkit2.h>
#include <stdlib.h>

extern void goVeloTabScriptMessage(int tabID, char *jsonMsg);
extern void goVeloWebViewURIChanged(int tabID, char *uri);
extern void goVeloWebViewTitleChanged(int tabID, char *title, char *uri);

static void velo_on_script_message(WebKitUserContentManager *manager,
                                   WebKitJavascriptResult *js_result,
                                   gpointer user_data) {
    (void)manager;
    int tab_id = GPOINTER_TO_INT(user_data);
    JSCValue *val = webkit_javascript_result_get_js_value(js_result);
    if (!val) {
        return;
    }
    char *str = jsc_value_to_string(val);
    if (str) {
        goVeloTabScriptMessage(tab_id, str);
        g_free(str);
    }
}

static void velo_on_notify_uri(GObject *obj, GParamSpec *pspec, gpointer user_data) {
    (void)pspec;
    int tab_id = GPOINTER_TO_INT(user_data);
    const gchar *uri = webkit_web_view_get_uri(WEBKIT_WEB_VIEW(obj));
    if (uri) {
        goVeloWebViewURIChanged(tab_id, (char *)uri);
    }
}

static void velo_on_notify_title(GObject *obj, GParamSpec *pspec, gpointer user_data) {
    (void)pspec;
    int tab_id = GPOINTER_TO_INT(user_data);
    const gchar *title = webkit_web_view_get_title(WEBKIT_WEB_VIEW(obj));
    const gchar *uri = webkit_web_view_get_uri(WEBKIT_WEB_VIEW(obj));
    goVeloWebViewTitleChanged(tab_id, (char *)(title ? title : ""), (char *)(uri ? uri : ""));
}

static void velo_connect_view_signals(GtkWidget *view, int tab_id) {
    g_signal_connect(view, "notify::uri", G_CALLBACK(velo_on_notify_uri), GINT_TO_POINTER(tab_id));
    g_signal_connect(view, "notify::title", G_CALLBACK(velo_on_notify_title), GINT_TO_POINTER(tab_id));
}

static GtkWidget* velo_create_tab_webview(int tab_id,
                                          const char *bridge_js,
                                          const char *init_js,
                                          gboolean debug_enabled) {
    WebKitUserContentManager *ucm = webkit_user_content_manager_new();
    g_signal_connect(ucm,
                     "script-message-received::veloTab",
                     G_CALLBACK(velo_on_script_message),
                     GINT_TO_POINTER(tab_id));
    webkit_user_content_manager_register_script_message_handler(ucm, "veloTab");

    if (bridge_js && bridge_js[0] != '\0') {
        WebKitUserScript *bridge = webkit_user_script_new(
            bridge_js,
            WEBKIT_USER_CONTENT_INJECT_TOP_FRAME,
            WEBKIT_USER_SCRIPT_INJECT_AT_DOCUMENT_START,
            NULL,
            NULL);
        webkit_user_content_manager_add_script(ucm, bridge);
        webkit_user_script_unref(bridge);
    }

    if (init_js && init_js[0] != '\0') {
        WebKitUserScript *script = webkit_user_script_new(
            init_js,
            WEBKIT_USER_CONTENT_INJECT_TOP_FRAME,
            WEBKIT_USER_SCRIPT_INJECT_AT_DOCUMENT_START,
            NULL,
            NULL);
        webkit_user_content_manager_add_script(ucm, script);
        webkit_user_script_unref(script);
    }

    GtkWidget *view = webkit_web_view_new_with_user_content_manager(ucm);
    g_object_unref(ucm);

    if (debug_enabled) {
        WebKitSettings *settings = webkit_web_view_get_settings(WEBKIT_WEB_VIEW(view));
        webkit_settings_set_enable_developer_extras(settings, TRUE);
    }

    return view;
}

// velo_ensure_layout wraps the primary webview_go widget inside a vertical GtkBox:
//   [0] chrome_view (fixed height topbar + tabs, never overlapped by YouTube/SPAs)
//   [1] GtkStack    (flex-expanding viewport holding primary or per-tab WebKitWebViews)
// Using native GTK3 containers avoids iframe restrictions (X-Frame-Options/CSP) on YouTube.
static void velo_ensure_layout(GtkWindow *window,
                               const char *chrome_bridge_js,
                               const char *chrome_init_js,
                               const char *chrome_html,
                               int chrome_height,
                               gboolean debug_enabled,
                               GtkWidget **out_chrome,
                               GtkWidget **out_stack,
                               GtkWidget **out_primary) {
    GtkWidget *child = gtk_bin_get_child(GTK_BIN(window));
    if (!child || GTK_IS_BOX(child)) {
        return;
    }

    GtkWidget *vbox = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
    GtkWidget *chrome = velo_create_tab_webview(0, chrome_bridge_js, chrome_init_js, debug_enabled);
    gtk_widget_set_size_request(chrome, -1, chrome_height > 0 ? chrome_height : 72);
    gtk_widget_set_vexpand(chrome, FALSE);
    gtk_widget_set_hexpand(chrome, TRUE);

    GtkWidget *stack = gtk_stack_new();
    gtk_stack_set_transition_type(GTK_STACK(stack), GTK_STACK_TRANSITION_TYPE_NONE);
    gtk_stack_set_homogeneous(GTK_STACK(stack), FALSE);
    gtk_widget_set_vexpand(stack, TRUE);
    gtk_widget_set_hexpand(stack, TRUE);

    g_object_ref(child);
    gtk_container_remove(GTK_CONTAINER(window), child);
    gtk_stack_add_named(GTK_STACK(stack), child, "primary");
    g_object_unref(child);

    velo_connect_view_signals(child, 0);

    gtk_box_pack_start(GTK_BOX(vbox), chrome, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(vbox), stack, TRUE, TRUE, 0);
    gtk_container_add(GTK_CONTAINER(window), vbox);

    if (chrome_html && chrome_html[0] != '\0') {
        webkit_web_view_load_html(WEBKIT_WEB_VIEW(chrome), chrome_html, "velo://chrome/");
    }

    gtk_widget_show(chrome);
    gtk_widget_show(child);
    gtk_widget_show(stack);
    gtk_widget_show(vbox);

    if (out_chrome) *out_chrome = chrome;
    if (out_stack) *out_stack = stack;
    if (out_primary) *out_primary = child;
}

static void velo_set_chrome_height(GtkWidget *chrome, int height) {
    if (!chrome) return;
    gtk_widget_set_size_request(chrome, -1, height > 0 ? height : 72);
}

static void velo_grab_focus(GtkWidget *widget) {
    if (!widget) return;
    gtk_widget_grab_focus(widget);
}

static void velo_stack_add_view(GtkWidget *stack, GtkWidget *view, const char *name) {
    gtk_stack_add_named(GTK_STACK(stack), view, name);
    gtk_widget_show(view);
}

static void velo_stack_show_named(GtkWidget *stack, const char *name) {
    if (!stack || !name) return;
    GtkWidget *child = gtk_stack_get_child_by_name(GTK_STACK(stack), name);
    if (child) {
        gtk_stack_set_visible_child(GTK_STACK(stack), child);
        gtk_widget_grab_focus(child);
    }
}

static void velo_stack_remove_view(GtkWidget *stack, GtkWidget *view) {
    if (!stack || !view) return;
    gtk_container_remove(GTK_CONTAINER(stack), view);
}

static void velo_view_load_uri(GtkWidget *view, const char *uri) {
    if (!view || !uri) return;
    webkit_web_view_load_uri(WEBKIT_WEB_VIEW(view), uri);
}

static void velo_view_reload(GtkWidget *view) {
    if (!view) return;
    webkit_web_view_reload(WEBKIT_WEB_VIEW(view));
}

static void velo_view_eval_js(GtkWidget *view, const char *js) {
    if (!view || !js) return;
    webkit_web_view_evaluate_javascript(WEBKIT_WEB_VIEW(view), js, -1, NULL, NULL, NULL, NULL, NULL);
}
*/
import "C"
import (
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"unsafe"

	webview "github.com/webview/webview_go"
)

type tabScriptMessage struct {
	ReqID  int             `json:"id"`
	Method string          `json:"method"`
	Args   json.RawMessage `json:"args"`
}

var (
	linuxBackendMu   sync.RWMutex
	activeLinuxOwner *LinuxBackend
)

//export goVeloTabScriptMessage
func goVeloTabScriptMessage(tabID C.int, jsonMsg *C.char) {
	if jsonMsg == nil {
		return
	}
	raw := C.GoString(jsonMsg)
	linuxBackendMu.RLock()
	owner := activeLinuxOwner
	linuxBackendMu.RUnlock()
	if owner == nil {
		return
	}
	owner.handleScriptMessage(int(tabID), raw)
}

//export goVeloWebViewURIChanged
func goVeloWebViewURIChanged(tabID C.int, uri *C.char) {
	if uri == nil {
		return
	}
	rawURI := C.GoString(uri)
	linuxBackendMu.RLock()
	owner := activeLinuxOwner
	linuxBackendMu.RUnlock()
	if owner == nil {
		return
	}
	owner.handleNativeURIChange(int(tabID), rawURI)
}

//export goVeloWebViewTitleChanged
func goVeloWebViewTitleChanged(tabID C.int, title *C.char, uri *C.char) {
	rawTitle := ""
	if title != nil {
		rawTitle = C.GoString(title)
	}
	rawURI := ""
	if uri != nil {
		rawURI = C.GoString(uri)
	}
	linuxBackendMu.RLock()
	owner := activeLinuxOwner
	linuxBackendMu.RUnlock()
	if owner == nil {
		return
	}
	owner.handleNativeTitleChange(int(tabID), rawTitle, rawURI)
}

// LinuxBackend hosts Velo Browser on Linux (GTK3 + WebKit2GTK 4.1) using a
// native vertical GtkBox:
//   - Top: dedicated chrome WebKitWebView (always visible, never hidden by YouTube/SPAs)
//   - Bottom: GtkStack holding either a single WebKitWebView (Light mode) or
//     independent live WebKitWebViews per tab (Real mode).
type LinuxBackend struct {
	w       webview.WebView
	debug   bool
	handler TabMessageHandler

	mu            sync.Mutex
	mode          string
	chromeView    *C.GtkWidget
	stack         *C.GtkWidget
	primaryView   *C.GtkWidget
	primaryTabID  int
	activeTabID   int
	views         map[int]*C.GtkWidget
	contentInitJS string
	chromeHTML    string
	chromeJS      string
	chromeHeight  int
}

// NewTabBackend creates the Linux GTK3 backend supporting both Light and Real modes
// inside the same native GtkBox + GtkStack layout.
func NewTabBackend(w webview.WebView, mode string, debug bool, handler TabMessageHandler) TabBackend {
	b := &LinuxBackend{
		w:       w,
		mode:    NormalizeTabMode(mode),
		debug:   debug,
		handler: handler,
		views:   make(map[int]*C.GtkWidget),
	}
	linuxBackendMu.Lock()
	activeLinuxOwner = b
	linuxBackendMu.Unlock()
	return b
}

func (b *LinuxBackend) Mode() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.mode
}

func (b *LinuxBackend) SetMode(mode string) {
	b.mu.Lock()
	b.mode = NormalizeTabMode(mode)
	b.mu.Unlock()
}

func (b *LinuxBackend) Init(contentJS string) error {
	b.mu.Lock()
	b.contentInitJS = contentJS
	b.mu.Unlock()
	b.w.Init(contentJS)
	return nil
}

func (b *LinuxBackend) SetupChrome(chromeHTML string, chromeJS string, toolbarHeight int) {
	b.mu.Lock()
	b.chromeHTML = chromeHTML
	b.chromeJS = chromeJS
	b.chromeHeight = toolbarHeight
	b.mu.Unlock()
}

func (b *LinuxBackend) Start(tab *Tab) {
	if tab == nil {
		return
	}
	b.ensureLayoutOnMain()
	b.mu.Lock()
	b.primaryTabID = tab.ID
	b.activeTabID = tab.ID
	b.mu.Unlock()
	b.showPrimary()
	b.w.Navigate(tab.URL)
}

func (b *LinuxBackend) BindExistingTab(tab *Tab) {
	if tab == nil {
		return
	}
	b.w.Dispatch(func() {
		b.ensureLayoutOnMain()
		b.mu.Lock()
		b.primaryTabID = tab.ID
		b.activeTabID = tab.ID
		b.mu.Unlock()
		b.showPrimary()
	})
}

func (b *LinuxBackend) EnsureTab(tab *Tab) {
	if tab == nil {
		return
	}
	if b.Mode() != TabModeReal {
		return
	}
	tabID := tab.ID
	targetURL := tab.URL

	b.w.Dispatch(func() {
		b.ensureLayoutOnMain()
		b.mu.Lock()
		if b.mode != TabModeReal || b.primaryTabID == tabID {
			b.mu.Unlock()
			return
		}
		if _, exists := b.views[tabID]; exists {
			b.mu.Unlock()
			return
		}
		if b.primaryTabID == 0 && b.primaryView != nil {
			b.primaryTabID = tabID
			b.mu.Unlock()
			if !isBlankURL(targetURL) {
				b.w.Navigate(targetURL)
			}
			return
		}
		initJS := b.contentInitJS
		stack := b.stack
		debug := b.debug
		b.mu.Unlock()

		if stack == nil {
			return
		}

		bridge := buildSecondaryBridgeJS(tabID)
		cBridge := C.CString(bridge)
		cInit := C.CString(initJS)
		cName := C.CString(tabWidgetName(tabID))
		defer C.free(unsafe.Pointer(cBridge))
		defer C.free(unsafe.Pointer(cInit))
		defer C.free(unsafe.Pointer(cName))

		var cDebug C.gboolean
		if debug {
			cDebug = 1
		}
		view := C.velo_create_tab_webview(C.int(tabID), cBridge, cInit, cDebug)
		C.velo_connect_view_signals(view, C.int(tabID))
		C.velo_stack_add_view(stack, view, cName)

		b.mu.Lock()
		b.views[tabID] = view
		b.mu.Unlock()

		if !isBlankURL(targetURL) {
			cURI := C.CString(targetURL)
			defer C.free(unsafe.Pointer(cURI))
			C.velo_view_load_uri(view, cURI)
		}
	})
}

func (b *LinuxBackend) ActivateTab(tab *Tab, reloadIfNeeded bool) {
	if tab == nil {
		return
	}
	if b.Mode() != TabModeReal {
		b.mu.Lock()
		b.primaryTabID = tab.ID
		b.activeTabID = tab.ID
		b.mu.Unlock()
		b.w.Dispatch(func() {
			b.showPrimary()
			if reloadIfNeeded {
				b.w.Navigate(tab.URL)
			}
		})
		return
	}

	b.EnsureTab(tab)
	tabID := tab.ID

	b.w.Dispatch(func() {
		b.ensureLayoutOnMain()
		b.mu.Lock()
		b.activeTabID = tabID
		isPrimary := b.primaryTabID == tabID
		stack := b.stack
		b.mu.Unlock()

		if stack == nil {
			return
		}
		name := tabWidgetName(tabID)
		if isPrimary {
			name = "primary"
		}
		cName := C.CString(name)
		defer C.free(unsafe.Pointer(cName))
		C.velo_stack_show_named(stack, cName)
	})
}

func (b *LinuxBackend) CloseTab(tabID int) {
	if b.Mode() != TabModeReal {
		return
	}
	b.w.Dispatch(func() {
		b.mu.Lock()
		if b.primaryTabID == tabID {
			b.primaryTabID = 0
			if b.activeTabID == tabID {
				b.activeTabID = 0
			}
			b.mu.Unlock()
			b.w.Navigate("about:blank")
			return
		}

		view, ok := b.views[tabID]
		stack := b.stack
		if ok {
			delete(b.views, tabID)
		}
		if b.activeTabID == tabID {
			b.activeTabID = 0
		}
		b.mu.Unlock()

		if ok && view != nil && stack != nil {
			C.velo_stack_remove_view(stack, view)
		}
	})
}

func (b *LinuxBackend) Navigate(tabID int, targetURL string) {
	b.w.Dispatch(func() {
		b.mu.Lock()
		isPrimary := b.mode != TabModeReal || b.primaryTabID == tabID
		view := b.views[tabID]
		b.mu.Unlock()

		if isPrimary {
			b.w.Navigate(targetURL)
			return
		}
		if view != nil {
			cURI := C.CString(targetURL)
			defer C.free(unsafe.Pointer(cURI))
			C.velo_view_load_uri(view, cURI)
		}
	})
}

func (b *LinuxBackend) Reload(tabID int, fallbackURL string) {
	b.w.Dispatch(func() {
		b.mu.Lock()
		isPrimary := b.mode != TabModeReal || b.primaryTabID == tabID
		view := b.views[tabID]
		b.mu.Unlock()

		if isPrimary {
			js := "if (!window.location.href || window.location.href === 'about:blank') { window.location.replace(" + quoteJSString(fallbackURL) + "); } else { window.location.reload(); }"
			b.w.Eval(js)
			return
		}
		if view != nil {
			C.velo_view_reload(view)
		}
	})
}

func (b *LinuxBackend) EvalChrome(js string) {
	b.w.Dispatch(func() {
		b.mu.Lock()
		chrome := b.chromeView
		b.mu.Unlock()
		if chrome == nil {
			b.w.Eval(js)
			return
		}
		cJS := C.CString(js)
		defer C.free(unsafe.Pointer(cJS))
		C.velo_view_eval_js(chrome, cJS)
	})
}

func (b *LinuxBackend) EvalActive(js string) {
	b.w.Dispatch(func() {
		b.mu.Lock()
		activeID := b.activeTabID
		isPrimary := b.mode != TabModeReal || b.primaryTabID == activeID || activeID == 0
		view := b.views[activeID]
		b.mu.Unlock()

		if isPrimary || view == nil {
			b.w.Eval(js)
			return
		}
		cJS := C.CString(js)
		defer C.free(unsafe.Pointer(cJS))
		C.velo_view_eval_js(view, cJS)
	})
}

func (b *LinuxBackend) EvalTab(tabID int, js string) {
	b.w.Dispatch(func() {
		if tabID == 0 {
			b.mu.Lock()
			chrome := b.chromeView
			b.mu.Unlock()
			if chrome != nil {
				cJS := C.CString(js)
				defer C.free(unsafe.Pointer(cJS))
				C.velo_view_eval_js(chrome, cJS)
				return
			}
		}

		b.mu.Lock()
		isPrimary := b.primaryTabID == tabID
		view := b.views[tabID]
		b.mu.Unlock()

		if isPrimary {
			b.w.Eval(js)
			return
		}
		if view != nil {
			cJS := C.CString(js)
			defer C.free(unsafe.Pointer(cJS))
			C.velo_view_eval_js(view, cJS)
		}
	})
}

func (b *LinuxBackend) FocusChrome() {
	b.w.Dispatch(func() {
		b.mu.Lock()
		chrome := b.chromeView
		b.mu.Unlock()
		if chrome != nil {
			C.velo_grab_focus(chrome)
		}
	})
}

func (b *LinuxBackend) SetChromeHeight(height int) {
	b.w.Dispatch(func() {
		b.mu.Lock()
		chrome := b.chromeView
		b.mu.Unlock()
		if chrome != nil {
			C.velo_set_chrome_height(chrome, C.int(height))
		}
	})
}

func (b *LinuxBackend) SetTitle(title string) {
	b.w.Dispatch(func() {
		b.w.SetTitle(title)
	})
}

func (b *LinuxBackend) Dispatch(fn func()) {
	b.w.Dispatch(fn)
}

func (b *LinuxBackend) ReleaseExtra() {
	b.w.Dispatch(func() {
		b.mu.Lock()
		stack := b.stack
		toRemove := make([]*C.GtkWidget, 0, len(b.views))
		for id, view := range b.views {
			if view != nil {
				toRemove = append(toRemove, view)
			}
			delete(b.views, id)
		}
		b.mode = TabModeLight
		b.mu.Unlock()

		if stack != nil {
			for _, view := range toRemove {
				C.velo_stack_remove_view(stack, view)
			}
			cPrimary := C.CString("primary")
			defer C.free(unsafe.Pointer(cPrimary))
			C.velo_stack_show_named(stack, cPrimary)
		}
	})
}

func (b *LinuxBackend) ensureLayoutOnMain() {
	b.mu.Lock()
	already := b.stack != nil && b.chromeView != nil
	chromeHTML := b.chromeHTML
	chromeJS := b.chromeJS
	chromeHeight := b.chromeHeight
	debug := b.debug
	b.mu.Unlock()
	if already {
		return
	}

	winPtr := b.w.Window()
	if winPtr == nil {
		return
	}

	bridge := buildSecondaryBridgeJS(0)
	cBridge := C.CString(bridge)
	cInit := C.CString(chromeJS)
	cHTML := C.CString(chromeHTML)
	defer C.free(unsafe.Pointer(cBridge))
	defer C.free(unsafe.Pointer(cInit))
	defer C.free(unsafe.Pointer(cHTML))

	var cDebug C.gboolean
	if debug {
		cDebug = 1
	}

	var chrome, stack, primary *C.GtkWidget
	C.velo_ensure_layout((*C.GtkWindow)(winPtr), cBridge, cInit, cHTML, C.int(chromeHeight), cDebug, &chrome, &stack, &primary)

	b.mu.Lock()
	if chrome != nil {
		b.chromeView = chrome
	}
	if stack != nil {
		b.stack = stack
	}
	if primary != nil {
		b.primaryView = primary
	}
	b.mu.Unlock()
}

func (b *LinuxBackend) showPrimary() {
	b.mu.Lock()
	stack := b.stack
	b.mu.Unlock()
	if stack == nil {
		return
	}
	cPrimary := C.CString("primary")
	defer C.free(unsafe.Pointer(cPrimary))
	C.velo_stack_show_named(stack, cPrimary)
}

func (b *LinuxBackend) resolveTabID(rawID int) int {
	if rawID > 0 {
		return rawID
	}
	b.mu.Lock()
	id := b.primaryTabID
	b.mu.Unlock()
	return id
}

func (b *LinuxBackend) handleNativeURIChange(rawTabID int, uri string) {
	if b.handler == nil || isBlankURL(uri) {
		return
	}
	tabID := b.resolveTabID(rawTabID)
	if tabID <= 0 {
		return
	}
	args, _ := json.Marshal([]string{uri})
	_, _ = b.handler(tabID, "veloRecordURL", string(args))
}

func (b *LinuxBackend) handleNativeTitleChange(rawTabID int, title, uri string) {
	if b.handler == nil {
		return
	}
	tabID := b.resolveTabID(rawTabID)
	if tabID <= 0 {
		return
	}
	args, _ := json.Marshal([]string{title, uri})
	_, _ = b.handler(tabID, "veloUpdateTitle", string(args))
}

func (b *LinuxBackend) handleScriptMessage(tabID int, raw string) {
	if b.handler == nil {
		return
	}
	var msg tabScriptMessage
	if err := json.Unmarshal([]byte(raw), &msg); err != nil {
		return
	}
	res, ok := b.handler(tabID, msg.Method, string(msg.Args))
	if msg.ReqID <= 0 || !ok {
		return
	}
	payload, err := json.Marshal(res)
	if err != nil {
		return
	}
	js := fmt.Sprintf("if (window.__veloResolve) window.__veloResolve(%d, %s);", msg.ReqID, string(payload))
	b.EvalTab(tabID, js)
}

func tabWidgetName(tabID int) string {
	return "tab-" + strconv.Itoa(tabID)
}

func buildSecondaryBridgeJS(tabID int) string {
	return fmt.Sprintf(`(function () {
  if (window.self !== window.top) return;
  const TAB_ID = %d;
  let seq = 1;
  const pending = Object.create(null);

  window.__veloResolve = function (id, val) {
    const fn = pending[id];
    if (!fn) return;
    delete pending[id];
    fn(val);
  };

  function call(method, args) {
    return new Promise(function (resolve) {
      const id = seq++;
      pending[id] = resolve;
      try {
        window.webkit.messageHandlers.veloTab.postMessage(JSON.stringify({
          id: id,
          tabId: TAB_ID,
          method: method,
          args: args || []
        }));
      } catch (_) {
        delete pending[id];
        resolve(null);
      }
    });
  }

  [
    "veloNavigate", "veloBack", "veloForward", "veloReload", "veloHome",
    "veloUpdateTitle", "veloRecordURL", "veloGetCurrentURL", "veloGetNavState",
    "veloNewTab", "veloCloseTab", "veloSwitchTab", "veloNextTab", "veloPrevTab",
    "veloSetSettings", "veloSetSettingsOpen", "veloFocusAddressBar", "veloRecordScroll"
  ].forEach(function (name) {
    window[name] = function () {
      return call(name, Array.prototype.slice.call(arguments));
    };
  });
})();`, tabID)
}
