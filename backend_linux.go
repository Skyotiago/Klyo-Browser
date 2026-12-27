//go:build linux && cgo

package main

/*
#cgo linux pkg-config: gtk+-3.0 webkit2gtk-4.1
#include <gtk/gtk.h>
#include <webkit2/webkit2.h>
#include <stdarg.h>
#include <stdlib.h>
#include <string.h>

extern void goVeloTabScriptMessage(int tabID, char *jsonMsg);
extern void goVeloDebugLog(char *tag, char *msg);
extern int goVeloResolveTabID(int rawID);
extern void goVeloWebViewURIChanged(int tabID, char *uri);
extern void goVeloWebViewTitleChanged(int tabID, char *title, char *uri);
extern void goVeloSettingsMode(char *mode);
extern void goVeloSettingsLang(char *lang);
extern void goVeloSettingsSaveCheck(gboolean save);
extern void goVeloSettingsClose(void);
extern void goVeloSettingsCloseButton(void);

static gboolean velo_on_enter_fullscreen(WebKitWebView *view, gpointer data);
static gboolean velo_on_leave_fullscreen(WebKitWebView *view, gpointer data);
static void velo_view_load_uri(GtkWidget *view, const char *uri);

static void velo_dbg(const char *tag, const char *fmt, ...) {
    va_list ap;
    va_start(ap, fmt);
    char *msg = g_strdup_vprintf(fmt, ap);
    va_end(ap);
    if (msg) {
        goVeloDebugLog((char *)(tag ? tag : "c"), msg);
        g_free(msg);
    }
}

// velo_raw_tab_label labels WebViews created in C (chrome uses 0 internally).
static void velo_raw_tab_label(int tab_id, char *buf, size_t buf_len) {
    if (tab_id <= 0) {
        g_strlcpy(buf, "chrome", buf_len);
    } else {
        g_snprintf(buf, buf_len, "%d", tab_id);
    }
}

// velo_tab_label resolves the logical tab ID through Go so the primary
// WebView (raw id 0) reports the same tab ID as Navigate/LoadUri logs.
// Negative raw IDs identify the chrome view.
static void velo_tab_label(int raw_id, char *buf, size_t buf_len) {
    if (raw_id < 0) {
        g_strlcpy(buf, "chrome", buf_len);
        return;
    }
    int resolved = goVeloResolveTabID(raw_id);
    if (resolved < 0) {
        g_strlcpy(buf, "chrome", buf_len);
    } else {
        g_snprintf(buf, buf_len, "%d", resolved);
    }
}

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

static const char *velo_load_event_name(WebKitLoadEvent event) {
    switch (event) {
        case WEBKIT_LOAD_STARTED: return "STARTED";
        case WEBKIT_LOAD_REDIRECTED: return "REDIRECTED";
        case WEBKIT_LOAD_COMMITTED: return "COMMITTED";
        case WEBKIT_LOAD_FINISHED: return "FINISHED";
        default: return "UNKNOWN";
    }
}

static const char *velo_nav_type_name(WebKitNavigationType type) {
    switch (type) {
        case WEBKIT_NAVIGATION_TYPE_LINK_CLICKED: return "LINK_CLICKED";
        case WEBKIT_NAVIGATION_TYPE_FORM_SUBMITTED: return "FORM_SUBMITTED";
        case WEBKIT_NAVIGATION_TYPE_BACK_FORWARD: return "BACK_FORWARD";
        case WEBKIT_NAVIGATION_TYPE_RELOAD: return "RELOAD";
        case WEBKIT_NAVIGATION_TYPE_FORM_RESUBMITTED: return "FORM_RESUBMITTED";
        case WEBKIT_NAVIGATION_TYPE_OTHER: return "OTHER";
        default: return "UNKNOWN";
    }
}

// VeloLoadRetryState tracks the one controlled retry allowed for a main frame
// load that fails with WebKitPolicyError 102 (frame load interrupted by
// policy change) or WebKitInternal 0 "Request canceled from preloader" (the
// YouTube service worker navigation preload was dropped). It is stored on the
// WebView and reset only on COMMITTED, never on FINISHED, so a failed load
// cannot loop its retry.
typedef struct {
    char *retry_uri;
    int retry_count;
} VeloLoadRetryState;

typedef struct {
    GtkWidget *view;
    char *uri;
} VeloRetryIdle;

static void velo_retry_state_free(gpointer data) {
    VeloLoadRetryState *st = data;
    if (!st) return;
    g_free(st->retry_uri);
    g_free(st);
}

static gboolean velo_retry_idle(gpointer data) {
    VeloRetryIdle *r = data;
    if (r->view && r->uri) {
        WebKitWebView *wv = WEBKIT_WEB_VIEW(r->view);
        if (webkit_web_view_is_loading(wv)) {
            velo_dbg("load-retry", "skipped view=%p uri=%s (already loading)", r->view, r->uri);
        } else {
            velo_dbg("load-retry", "view=%p uri=%s", r->view, r->uri);
            velo_view_load_uri(r->view, r->uri);
        }
    }
    if (r->view) g_object_unref(r->view);
    g_free(r->uri);
    g_free(r);
    return G_SOURCE_REMOVE;
}

static void velo_on_load_changed(WebKitWebView *view, WebKitLoadEvent event, gpointer data) {
    char tab_label[32];
    velo_tab_label(GPOINTER_TO_INT(data), tab_label, sizeof(tab_label));
    const gchar *uri = webkit_web_view_get_uri(view);
    if (event == WEBKIT_LOAD_COMMITTED) {
        VeloLoadRetryState *st = g_object_get_data(G_OBJECT(view), "velo-load-retry");
        if (st) {
            st->retry_count = 0;
            g_clear_pointer(&st->retry_uri, g_free);
        }
    } else if (event == WEBKIT_LOAD_FINISHED) {
        g_object_set_data(G_OBJECT(view), "velo-pending-uri", NULL);
    }
    velo_dbg("load-changed", "tab=%s event=%s uri=%s view=%p", tab_label, velo_load_event_name(event), uri ? uri : "", view);
}

static gboolean velo_on_load_failed(WebKitWebView *view,
                                    WebKitLoadEvent event,
                                    const gchar *failing_uri,
                                    GError *error,
                                    gpointer data) {
    char tab_label[32];
    velo_tab_label(GPOINTER_TO_INT(data), tab_label, sizeof(tab_label));
    const gchar *domain = (error && error->domain) ? g_quark_to_string(error->domain) : "none";
    int code = error ? error->code : 0;
    const gchar *view_uri = webkit_web_view_get_uri(view);
    gboolean is_main = (failing_uri && failing_uri[0] &&
                        (!view_uri || !view_uri[0] || g_strcmp0(failing_uri, view_uri) == 0)) ? TRUE : FALSE;
    gboolean policy_102 = (domain && g_strcmp0(domain, "WebKitPolicyError") == 0 && code == 102) ? TRUE : FALSE;
    gboolean internal_preloader = (domain && g_strcmp0(domain, "WebKitInternal") == 0 && code == 0 &&
                                   error && error->message && strstr(error->message, "preloader") != NULL) ? TRUE : FALSE;
    gboolean retryable = (policy_102 || internal_preloader) ? TRUE : FALSE;
    gboolean retried = FALSE;
    int retry_count = 0;

    // Allow at most one automatic retry for a main frame first load that fails
    // with policy error 102 or the service worker preloader cancellation. The
    // counter is per URI and only reset when a load commits, so a second error
    // on the same URI never loops. Returning TRUE here suppresses the stock
    // error page until the single retry is spent.
    if (is_main && retryable && failing_uri && failing_uri[0]) {
        VeloLoadRetryState *st = g_object_get_data(G_OBJECT(view), "velo-load-retry");
        if (!st) {
            st = g_new0(VeloLoadRetryState, 1);
            g_object_set_data_full(G_OBJECT(view), "velo-load-retry", st, velo_retry_state_free);
        }
        if (st->retry_uri && g_strcmp0(st->retry_uri, failing_uri) != 0) {
            st->retry_count = 0;
            g_clear_pointer(&st->retry_uri, g_free);
        }
        retry_count = st->retry_count;
        if (st->retry_count < 1) {
            st->retry_count++;
            g_free(st->retry_uri);
            st->retry_uri = g_strdup(failing_uri);
            retried = TRUE;
            VeloRetryIdle *r = g_new0(VeloRetryIdle, 1);
            r->view = GTK_WIDGET(g_object_ref(view));
            r->uri = g_strdup(failing_uri);
            g_idle_add(velo_retry_idle, r);
        }
    }

    velo_dbg("load-failed", "tab=%s event=%s domain=%s code=%d uri=%s isMainFrame=%d view=%p retry=%d retryCount=%d message=%s",
             tab_label, velo_load_event_name(event), domain ? domain : "(null)", code,
             failing_uri ? failing_uri : "", is_main ? 1 : 0, view,
             retried ? 1 : 0, retry_count,
             (error && error->message) ? error->message : "");
    return retried ? TRUE : FALSE;
}

static gboolean velo_on_decide_policy(WebKitWebView *view,
                                      WebKitPolicyDecision *decision,
                                      WebKitPolicyDecisionType decision_type,
                                      gpointer data) {
    char tab_label[32];
    velo_tab_label(GPOINTER_TO_INT(data), tab_label, sizeof(tab_label));
    const gchar *view_uri = webkit_web_view_get_uri(view);
    const gchar *uri = "";
    const gchar *dtype = "UNKNOWN";
    const gchar *ntype = "";
    const gchar *frame_name = "";
    const gchar *mime = "";
    gboolean mime_supported = TRUE;
    gboolean is_redirect = FALSE;
    gboolean user_gesture = FALSE;

    if (decision_type == WEBKIT_POLICY_DECISION_TYPE_NAVIGATION_ACTION ||
        decision_type == WEBKIT_POLICY_DECISION_TYPE_NEW_WINDOW_ACTION) {
        dtype = (decision_type == WEBKIT_POLICY_DECISION_TYPE_NAVIGATION_ACTION)
                    ? "NAVIGATION_ACTION" : "NEW_WINDOW_ACTION";
        WebKitNavigationAction *action = webkit_navigation_policy_decision_get_navigation_action(
            WEBKIT_NAVIGATION_POLICY_DECISION(decision));
        if (action) {
            WebKitURIRequest *request = webkit_navigation_action_get_request(action);
            if (request) {
                const gchar *request_uri = webkit_uri_request_get_uri(request);
                if (request_uri) uri = request_uri;
            }
            ntype = velo_nav_type_name(webkit_navigation_action_get_navigation_type(action));
            is_redirect = webkit_navigation_action_is_redirect(action);
            user_gesture = webkit_navigation_action_is_user_gesture(action);
            const gchar *name = webkit_navigation_action_get_frame_name(action);
            if (name) frame_name = name;
        }
    } else if (decision_type == WEBKIT_POLICY_DECISION_TYPE_RESPONSE) {
        dtype = "RESPONSE";
        WebKitResponsePolicyDecision *response_decision = WEBKIT_RESPONSE_POLICY_DECISION(decision);
        WebKitURIResponse *response = webkit_response_policy_decision_get_response(response_decision);
        if (response) {
            const gchar *response_uri = webkit_uri_response_get_uri(response);
            if (response_uri) uri = response_uri;
            const gchar *response_mime = webkit_uri_response_get_mime_type(response);
            if (response_mime) mime = response_mime;
        }
        mime_supported = webkit_response_policy_decision_is_mime_type_supported(response_decision) ? TRUE : FALSE;
    }

    gboolean is_main = (view_uri && uri[0] && g_strcmp0(view_uri, uri) == 0) ? TRUE : FALSE;

    // Allow main-frame NAVIGATION_ACTION and RESPONSE decisions explicitly.
    // A RESPONSE with no URI or with an empty/unknown MIME type must never be
    // ignored or handled by the default path: WebKit can turn that into a
    // policy change that interrupts the main frame (WebKitPolicyError 102).
    gboolean use_decision = FALSE;
    if (decision_type == WEBKIT_POLICY_DECISION_TYPE_NAVIGATION_ACTION && is_main) {
        webkit_policy_decision_use(decision);
        use_decision = TRUE;
    } else if (decision_type == WEBKIT_POLICY_DECISION_TYPE_RESPONSE) {
        gboolean no_uri = (uri[0] == '\0');
        gboolean no_mime = (mime[0] == '\0');
        if (is_main || no_uri || no_mime || !mime_supported) {
            webkit_policy_decision_use(decision);
            use_decision = TRUE;
        }
    }

    velo_dbg("decide-policy", "tab=%s type=%s uri=%s isMainFrame=%d navType=%s frameName=%s isRedirect=%d userGesture=%d mime=%s mimeSupported=%d action=%s view=%p",
             tab_label, dtype, uri, is_main ? 1 : 0,
             ntype[0] ? ntype : "-", frame_name[0] ? frame_name : "-",
             is_redirect ? 1 : 0, user_gesture ? 1 : 0,
             mime[0] ? mime : "-", mime_supported ? 1 : 0,
             use_decision ? "use" : "default", view);
    return use_decision ? TRUE : FALSE;
}

static void velo_on_web_process_terminated(WebKitWebView *view,
                                           WebKitWebProcessTerminationReason reason,
                                           gpointer data) {
    char tab_label[32];
    velo_tab_label(GPOINTER_TO_INT(data), tab_label, sizeof(tab_label));
    const gchar *uri = webkit_web_view_get_uri(view);
    const char *reason_name = "UNKNOWN";
    switch (reason) {
        case WEBKIT_WEB_PROCESS_CRASHED: reason_name = "CRASHED"; break;
        case WEBKIT_WEB_PROCESS_EXCEEDED_MEMORY_LIMIT: reason_name = "EXCEEDED_MEMORY_LIMIT"; break;
        default: break;
    }
    velo_dbg("web-process-terminated", "tab=%s reason=%s uri=%s view=%p", tab_label, reason_name, uri ? uri : "", view);
}

static void velo_connect_load_debug_signals(GtkWidget *view, int tab_id) {
    g_signal_connect(view, "load-changed", G_CALLBACK(velo_on_load_changed), GINT_TO_POINTER(tab_id));
    g_signal_connect(view, "load-failed", G_CALLBACK(velo_on_load_failed), GINT_TO_POINTER(tab_id));
    g_signal_connect(view, "decide-policy", G_CALLBACK(velo_on_decide_policy), GINT_TO_POINTER(tab_id));
    g_signal_connect(view, "web-process-terminated", G_CALLBACK(velo_on_web_process_terminated), GINT_TO_POINTER(tab_id));
}

static void velo_connect_view_signals(GtkWidget *view, int tab_id) {
    g_signal_connect(view, "notify::uri", G_CALLBACK(velo_on_notify_uri), GINT_TO_POINTER(tab_id));
    g_signal_connect(view, "notify::title", G_CALLBACK(velo_on_notify_title), GINT_TO_POINTER(tab_id));
    g_signal_connect(view, "enter-fullscreen", G_CALLBACK(velo_on_enter_fullscreen), NULL);
    g_signal_connect(view, "leave-fullscreen", G_CALLBACK(velo_on_leave_fullscreen), NULL);
    velo_connect_load_debug_signals(view, tab_id);
    char tab_label[32];
    velo_tab_label(tab_id, tab_label, sizeof(tab_label));
    velo_dbg("view", "signals connected tab=%s view=%p", tab_label, view);
}

static GtkWidget* velo_create_tab_webview(int tab_id,
                                          const char *bridge_js,
                                          const char *init_js,
                                          gboolean debug_enabled) {
    char tab_label[32];
    velo_raw_tab_label(tab_id, tab_label, sizeof(tab_label));
    velo_dbg("view", "init tab=%s bridge_js=%s init_js=%s debug=%d",
             tab_label,
             (bridge_js && bridge_js[0] != '\0') ? "yes" : "no",
             (init_js && init_js[0] != '\0') ? "yes" : "no",
             debug_enabled ? 1 : 0);
    WebKitUserContentManager *ucm = webkit_user_content_manager_new();
    g_signal_connect(ucm,
                     "script-message-received::klyoTab",
                     G_CALLBACK(velo_on_script_message),
                     GINT_TO_POINTER(tab_id));
    webkit_user_content_manager_register_script_message_handler(ucm, "klyoTab");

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
    WebKitWebContext *ctx = webkit_web_view_get_context(WEBKIT_WEB_VIEW(view));
    WebKitWebsiteDataManager *data_manager = ctx ? webkit_web_context_get_website_data_manager(ctx) : NULL;
    WebKitCookieManager *cookie_manager = data_manager ? webkit_website_data_manager_get_cookie_manager(data_manager) : NULL;
    const gchar *base_data_dir = data_manager ? webkit_website_data_manager_get_base_data_directory(data_manager) : NULL;
    velo_dbg("view", "created tab=%s view=%p ucm=%p context=%p context_is_default=%d data_manager=%p base_data_dir=%s cookie_manager=%p",
             tab_label, view, ucm, ctx,
             (ctx && ctx == webkit_web_context_get_default()) ? 1 : 0,
             data_manager, base_data_dir ? base_data_dir : "(default)", cookie_manager);
    g_object_unref(ucm);

    if (debug_enabled) {
        WebKitSettings *settings = webkit_web_view_get_settings(WEBKIT_WEB_VIEW(view));
        webkit_settings_set_enable_developer_extras(settings, TRUE);
    }

    return view;
}

typedef struct {
    GtkWidget *panel;
    GtkWidget *backdrop;
    GtkWidget *title;
    GtkWidget *mode_light;
    GtkWidget *mode_real;
    GtkWidget *mode_hint;
    GtkWidget *lang_pt;
    GtkWidget *lang_en;
    GtkWidget *save_check;
    GtkWidget *footer;
    GtkWidget *label_mode;
    GtkWidget *label_lang;
    GtkWidget *scrolled;
    gboolean updating;
    int panel_height;
} VeloSettingsPanel;

static VeloSettingsPanel g_velo_settings = {0};

typedef struct {
    GtkWidget *overlay;
    GtkWidget *vbox;
    GtkWidget *chrome;
    GtkWidget *stack;
    gboolean active;
    gboolean chrome_was_visible;
    gboolean settings_was_visible;
    gint vbox_spacing;
    gint stack_margin_top, stack_margin_bottom, stack_margin_start, stack_margin_end;
    gint overlay_margin_top, overlay_margin_bottom, overlay_margin_start, overlay_margin_end;
} VeloFullscreenState;

static VeloFullscreenState g_velo_fullscreen = {0};

static void velo_set_fullscreen(gboolean fullscreen);

static void velo_settings_ensure_css(void) {
    static gboolean loaded = FALSE;
    if (loaded) return;
    loaded = TRUE;
    GtkCssProvider *provider = gtk_css_provider_new();
    gtk_css_provider_load_from_data(provider,
        ".velo-settings-panel { background-color: #18191c; color: #f3f4f6; border: 1px solid #2c2f36; border-radius: 10px; box-shadow: 0 8px 24px rgba(0,0,0,0.45); }\n"
        ".velo-settings-panel label { color: #f3f4f6; }\n"
        ".velo-settings-panel button { background-image: none; background-color: transparent; color: #f3f4f6; border: 1px solid transparent; box-shadow: none; text-shadow: none; }\n"
        ".velo-settings-panel button:hover { background-color: #252830; border-color: #2c2f36; }\n"
        ".velo-settings-panel button:checked { background-color: #1f2a3d; border-color: #60a5fa; color: #f3f4f6; }\n"
        ".velo-settings-panel button:focus { outline: 2px solid #60a5fa; outline-offset: -2px; }\n"
        ".velo-settings-title { font-weight: 600; font-size: 13px; color: #f3f4f6; }\n"
        ".velo-settings-panel button.velo-settings-close { min-width: 24px; min-height: 24px; padding: 0; font-size: 15px; font-weight: 600; color: #f3f4f6; }\n"
        ".velo-settings-radio { padding: 5px 8px; font-size: 12px; font-weight: 500; color: #f3f4f6; }\n"
        ".velo-settings-check { padding: 4px 2px; font-size: 12px; color: #f3f4f6; }\n"
        ".velo-settings-label { font-size: 11px; font-weight: 600; color: #9ca3af; }\n"
        ".velo-settings-hint { font-size: 11px; color: #9ca3af; }\n"
        ".velo-settings-footer-label { font-size: 10px; color: #9ca3af; }\n"
        ".velo-settings-panel button.velo-save-btn { padding: 6px 12px; font-weight: 600; background-image: none; background-color: #2563eb; color: #ffffff; border: 1px solid #2563eb; border-radius: 6px; box-shadow: none; text-shadow: none; }\n"
        ".velo-settings-panel button.velo-save-btn:hover { background-color: #1d4ed8; background-image: none; border-color: #1d4ed8; color: #ffffff; }\n"
        ".velo-settings-panel button.velo-save-btn:active { background-color: #1e40af; background-image: none; border-color: #1e40af; color: #ffffff; }\n"
        ".velo-settings-panel button.velo-save-btn:focus { outline: 2px solid #60a5fa; outline-offset: 2px; }\n"
        ".velo-settings-panel button.velo-save-btn label { color: #ffffff; }\n"
        ".velo-settings-panel button.velo-settings-radio:checked { background-image: none; background-color: #1f2a3d; border-color: #60a5fa; color: #f3f4f6; }\n"
        ".velo-settings-panel button.velo-settings-radio:checked label { color: #f3f4f6; }\n"
        ".velo-settings-panel button.velo-settings-radio:hover { background-image: none; background-color: #252830; color: #f3f4f6; }\n"
        ".velo-settings-panel button.velo-settings-radio:focus { outline: 2px solid #60a5fa; outline-offset: -2px; }\n"
        ".velo-settings-panel button.velo-settings-check:checked { background-image: none; color: #f3f4f6; }\n"
        ".velo-settings-backdrop { background-color: rgba(0, 0, 0, 0.10); }\n",
        -1, NULL);
    gtk_style_context_add_provider_for_screen(gdk_screen_get_default(),
        GTK_STYLE_PROVIDER(provider), GTK_STYLE_PROVIDER_PRIORITY_APPLICATION);
    g_object_unref(provider);
}

static void velo_on_settings_close(GtkButton *btn, gpointer data) {
    (void)btn;
    (void)data;
    goVeloSettingsClose();
}

static gboolean velo_on_settings_backdrop_press(GtkWidget *widget, GdkEventButton *event, gpointer data) {
    (void)widget;
    (void)event;
    (void)data;
    goVeloSettingsClose();
    return TRUE;
}

static void velo_on_settings_mode_light(GtkToggleButton *btn, gpointer data) {
    (void)data;
    if (g_velo_settings.updating) return;
    if (gtk_toggle_button_get_active(btn)) goVeloSettingsMode("light");
}

static void velo_on_settings_mode_real(GtkToggleButton *btn, gpointer data) {
    (void)data;
    if (g_velo_settings.updating) return;
    if (gtk_toggle_button_get_active(btn)) goVeloSettingsMode("real");
}

static void velo_on_settings_lang_pt(GtkToggleButton *btn, gpointer data) {
    (void)data;
    if (g_velo_settings.updating) return;
    if (gtk_toggle_button_get_active(btn)) goVeloSettingsLang("pt");
}

static void velo_on_settings_lang_en(GtkToggleButton *btn, gpointer data) {
    (void)data;
    if (g_velo_settings.updating) return;
    if (gtk_toggle_button_get_active(btn)) goVeloSettingsLang("en");
}

static void velo_on_settings_save_check(GtkToggleButton *btn, gpointer data) {
    (void)data;
    if (g_velo_settings.updating) return;
    goVeloSettingsSaveCheck(gtk_toggle_button_get_active(btn));
}

static GtkWidget* velo_settings_label(const char *css_class) {
    GtkWidget *label = gtk_label_new("");
    gtk_style_context_add_class(gtk_widget_get_style_context(label), css_class);
    gtk_widget_set_halign(label, GTK_ALIGN_START);
    return label;
}

static void velo_build_settings_panel(GtkOverlay *overlay) {
    velo_settings_ensure_css();
    if (g_velo_settings.panel) return;

    // Transparent backdrop below the panel catches clicks outside Settings and
    // closes the panel without forwarding the click to the page or chrome.
    GtkWidget *backdrop = gtk_event_box_new();
    gtk_event_box_set_visible_window(GTK_EVENT_BOX(backdrop), TRUE);
    gtk_style_context_add_class(gtk_widget_get_style_context(backdrop), "velo-settings-backdrop");
    gtk_widget_set_halign(backdrop, GTK_ALIGN_FILL);
    gtk_widget_set_valign(backdrop, GTK_ALIGN_FILL);
    gtk_widget_set_hexpand(backdrop, TRUE);
    gtk_widget_set_vexpand(backdrop, TRUE);
    g_signal_connect(backdrop, "button-press-event", G_CALLBACK(velo_on_settings_backdrop_press), NULL);
    gtk_overlay_add_overlay(overlay, backdrop);

    GtkWidget *panel = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
    gtk_style_context_add_class(gtk_widget_get_style_context(panel), "velo-settings-panel");
    gtk_widget_set_size_request(panel, 320, -1);
    gtk_widget_set_halign(panel, GTK_ALIGN_END);
    gtk_widget_set_valign(panel, GTK_ALIGN_START);
    gtk_widget_set_margin_top(panel, 10);
    gtk_widget_set_margin_bottom(panel, 6);
    gtk_widget_set_margin_end(panel, 8);

    GtkWidget *header = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
    gtk_widget_set_margin_start(header, 12);
    gtk_widget_set_margin_end(header, 12);
    gtk_widget_set_margin_top(header, 10);
    gtk_widget_set_margin_bottom(header, 4);
    GtkWidget *title = velo_settings_label("velo-settings-title");
    gtk_widget_set_hexpand(title, TRUE);
    GtkWidget *close_btn = gtk_button_new_with_label("×");
    gtk_button_set_relief(GTK_BUTTON(close_btn), GTK_RELIEF_NONE);
    gtk_style_context_add_class(gtk_widget_get_style_context(close_btn), "velo-settings-close");
    g_signal_connect(close_btn, "clicked", G_CALLBACK(velo_on_settings_close), NULL);
    gtk_box_pack_start(GTK_BOX(header), title, TRUE, TRUE, 0);
    gtk_box_pack_end(GTK_BOX(header), close_btn, FALSE, FALSE, 0);

    GtkWidget *scrolled = gtk_scrolled_window_new(NULL, NULL);
    gtk_scrolled_window_set_policy(GTK_SCROLLED_WINDOW(scrolled), GTK_POLICY_NEVER, GTK_POLICY_AUTOMATIC);
    gtk_scrolled_window_set_shadow_type(GTK_SCROLLED_WINDOW(scrolled), GTK_SHADOW_NONE);
    gtk_scrolled_window_set_propagate_natural_height(GTK_SCROLLED_WINDOW(scrolled), TRUE);
    gtk_scrolled_window_set_propagate_natural_width(GTK_SCROLLED_WINDOW(scrolled), FALSE);
    gtk_widget_set_vexpand(scrolled, FALSE);
    gtk_widget_set_hexpand(scrolled, TRUE);

    GtkWidget *body = gtk_box_new(GTK_ORIENTATION_VERTICAL, 8);
    gtk_widget_set_margin_start(body, 12);
    gtk_widget_set_margin_end(body, 12);
    gtk_widget_set_margin_top(body, 6);
    gtk_widget_set_margin_bottom(body, 14);

    GtkWidget *label_mode = velo_settings_label("velo-settings-label");
    GtkWidget *mode_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 4);
    gtk_box_set_homogeneous(GTK_BOX(mode_row), TRUE);
    GtkWidget *mode_light = gtk_radio_button_new(NULL);
    gtk_toggle_button_set_mode(GTK_TOGGLE_BUTTON(mode_light), FALSE);
    gtk_style_context_add_class(gtk_widget_get_style_context(mode_light), "velo-settings-radio");
    gtk_button_set_label(GTK_BUTTON(mode_light), "Leve");
    GtkWidget *mode_real = gtk_radio_button_new_from_widget(GTK_RADIO_BUTTON(mode_light));
    gtk_toggle_button_set_mode(GTK_TOGGLE_BUTTON(mode_real), FALSE);
    gtk_style_context_add_class(gtk_widget_get_style_context(mode_real), "velo-settings-radio");
    gtk_button_set_label(GTK_BUTTON(mode_real), "Real");
    g_signal_connect(mode_light, "toggled", G_CALLBACK(velo_on_settings_mode_light), NULL);
    g_signal_connect(mode_real, "toggled", G_CALLBACK(velo_on_settings_mode_real), NULL);
    gtk_box_pack_start(GTK_BOX(mode_row), mode_light, TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(mode_row), mode_real, TRUE, TRUE, 0);

    GtkWidget *hint = gtk_label_new("");
    gtk_label_set_line_wrap(GTK_LABEL(hint), TRUE);
    gtk_label_set_xalign(GTK_LABEL(hint), 0.0f);
    gtk_label_set_max_width_chars(GTK_LABEL(hint), 36);
    gtk_style_context_add_class(gtk_widget_get_style_context(hint), "velo-settings-hint");
    gtk_widget_set_halign(hint, GTK_ALIGN_START);

    GtkWidget *label_lang = velo_settings_label("velo-settings-label");
    GtkWidget *lang_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 4);
    gtk_box_set_homogeneous(GTK_BOX(lang_row), TRUE);
    GtkWidget *lang_pt = gtk_radio_button_new(NULL);
    gtk_toggle_button_set_mode(GTK_TOGGLE_BUTTON(lang_pt), FALSE);
    gtk_style_context_add_class(gtk_widget_get_style_context(lang_pt), "velo-settings-radio");
    gtk_button_set_label(GTK_BUTTON(lang_pt), "Português (PT)");
    GtkWidget *lang_en = gtk_radio_button_new_from_widget(GTK_RADIO_BUTTON(lang_pt));
    gtk_toggle_button_set_mode(GTK_TOGGLE_BUTTON(lang_en), FALSE);
    gtk_style_context_add_class(gtk_widget_get_style_context(lang_en), "velo-settings-radio");
    gtk_button_set_label(GTK_BUTTON(lang_en), "English (EN)");
    g_signal_connect(lang_pt, "toggled", G_CALLBACK(velo_on_settings_lang_pt), NULL);
    g_signal_connect(lang_en, "toggled", G_CALLBACK(velo_on_settings_lang_en), NULL);
    gtk_box_pack_start(GTK_BOX(lang_row), lang_pt, TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(lang_row), lang_en, TRUE, TRUE, 0);

    GtkWidget *save_check = gtk_check_button_new_with_label("Incluir persistência JSON ao guardar");
    gtk_style_context_add_class(gtk_widget_get_style_context(save_check), "velo-settings-check");
    g_signal_connect(save_check, "toggled", G_CALLBACK(velo_on_settings_save_check), NULL);

    gtk_box_pack_start(GTK_BOX(body), label_mode, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(body), mode_row, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(body), hint, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(body), label_lang, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(body), lang_row, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(body), save_check, FALSE, FALSE, 0);
    gtk_container_add(GTK_CONTAINER(scrolled), body);

    GtkWidget *footer_box = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
    gtk_widget_set_margin_start(footer_box, 12);
    gtk_widget_set_margin_end(footer_box, 12);
    gtk_widget_set_margin_top(footer_box, 2);
    gtk_widget_set_margin_bottom(footer_box, 6);
    GtkWidget *footer_label = velo_settings_label("velo-settings-footer-label");
    gtk_widget_set_halign(footer_label, GTK_ALIGN_CENTER);
    gtk_box_pack_start(GTK_BOX(footer_box), footer_label, FALSE, FALSE, 0);

    gtk_box_pack_start(GTK_BOX(panel), header, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(panel), scrolled, TRUE, TRUE, 0);
    gtk_box_pack_start(GTK_BOX(panel), footer_box, FALSE, FALSE, 0);

    gtk_overlay_add_overlay(overlay, panel);

    g_velo_settings.panel = panel;
    g_velo_settings.backdrop = backdrop;
    g_velo_settings.title = title;
    g_velo_settings.mode_light = mode_light;
    g_velo_settings.mode_real = mode_real;
    g_velo_settings.mode_hint = hint;
    g_velo_settings.lang_pt = lang_pt;
    g_velo_settings.lang_en = lang_en;
    g_velo_settings.save_check = save_check;
    g_velo_settings.footer = footer_label;
    g_velo_settings.label_mode = label_mode;
    g_velo_settings.label_lang = label_lang;
    g_velo_settings.scrolled = scrolled;

    gtk_widget_show_all(panel);
    gtk_widget_hide(panel);
    gtk_widget_show(backdrop);
    gtk_widget_hide(backdrop);
}

// Caps the scrollable settings body to the overlay height so the panel
// shrink-wraps to its content and can never be clipped outside the window.
static void velo_on_overlay_allocate(GtkWidget *overlay, GdkRectangle *allocation, gpointer data) {
    (void)overlay;
    (void)data;
    if (!g_velo_settings.scrolled) return;
    int avail = allocation->height - 12 - 90;
    if (avail < 80) {
        avail = allocation->height > 0 ? allocation->height - 12 - 90 : 80;
    }
    if (avail < 80) {
        avail = 80;
    }
    if (avail != g_velo_settings.panel_height) {
        g_velo_settings.panel_height = avail;
        gtk_scrolled_window_set_max_content_height(GTK_SCROLLED_WINDOW(g_velo_settings.scrolled), avail);
    }
}

static void velo_settings_set_texts(const char *title,
                                    const char *label_mode,
                                    const char *mode_light,
                                    const char *mode_real,
                                    const char *hint,
                                    const char *label_lang,
                                    const char *lang_pt,
                                    const char *lang_en,
                                    const char *save_label,
                                    const char *save_btn,
                                    const char *footer) {
    if (!g_velo_settings.panel) return;
    g_velo_settings.updating = TRUE;
    gtk_label_set_text(GTK_LABEL(g_velo_settings.title), title);
    gtk_label_set_text(GTK_LABEL(g_velo_settings.mode_hint), hint);
    gtk_button_set_label(GTK_BUTTON(g_velo_settings.mode_light), mode_light);
    gtk_button_set_label(GTK_BUTTON(g_velo_settings.mode_real), mode_real);
    gtk_button_set_label(GTK_BUTTON(g_velo_settings.lang_pt), lang_pt);
    gtk_button_set_label(GTK_BUTTON(g_velo_settings.lang_en), lang_en);
    gtk_button_set_label(GTK_BUTTON(g_velo_settings.save_check), save_label);
    (void)save_btn;
    gtk_label_set_text(GTK_LABEL(g_velo_settings.footer), footer);
    gtk_label_set_text(GTK_LABEL(g_velo_settings.label_mode), label_mode);
    gtk_label_set_text(GTK_LABEL(g_velo_settings.label_lang), label_lang);
    g_velo_settings.updating = FALSE;
}

static void velo_settings_set_state(const char *mode, const char *lang, gboolean save) {
    if (!g_velo_settings.panel) return;
    g_velo_settings.updating = TRUE;
    if (mode && strcmp(mode, "real") == 0) {
        gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(g_velo_settings.mode_real), TRUE);
    } else {
        gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(g_velo_settings.mode_light), TRUE);
    }
    if (lang && strcmp(lang, "en") == 0) {
        gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(g_velo_settings.lang_en), TRUE);
    } else {
        gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(g_velo_settings.lang_pt), TRUE);
    }
    gtk_toggle_button_set_active(GTK_TOGGLE_BUTTON(g_velo_settings.save_check), save ? TRUE : FALSE);
    g_velo_settings.updating = FALSE;
}

static void velo_settings_show(gboolean visible) {
    if (!g_velo_settings.panel) return;
    gboolean show = visible && !g_velo_fullscreen.active;
    gtk_widget_set_visible(g_velo_settings.panel, show);
    if (g_velo_settings.backdrop) {
        gtk_widget_set_visible(g_velo_settings.backdrop, show);
    }
}

static void velo_set_fullscreen(gboolean fullscreen) {
    if (fullscreen) {
        if (g_velo_fullscreen.active) return;
        g_velo_fullscreen.active = TRUE;
        if (g_velo_fullscreen.chrome) {
            g_velo_fullscreen.chrome_was_visible = gtk_widget_get_visible(g_velo_fullscreen.chrome);
            gtk_widget_set_visible(g_velo_fullscreen.chrome, FALSE);
        }
        if (g_velo_settings.panel) {
            g_velo_fullscreen.settings_was_visible = gtk_widget_get_visible(g_velo_settings.panel);
            velo_settings_show(FALSE);
        }
        if (g_velo_fullscreen.vbox) {
            g_velo_fullscreen.vbox_spacing = gtk_box_get_spacing(GTK_BOX(g_velo_fullscreen.vbox));
            gtk_box_set_spacing(GTK_BOX(g_velo_fullscreen.vbox), 0);
            gtk_widget_set_margin_top(g_velo_fullscreen.vbox, 0);
            gtk_widget_set_margin_bottom(g_velo_fullscreen.vbox, 0);
            gtk_widget_set_margin_start(g_velo_fullscreen.vbox, 0);
            gtk_widget_set_margin_end(g_velo_fullscreen.vbox, 0);
        }
        if (g_velo_fullscreen.stack) {
            g_velo_fullscreen.stack_margin_top = gtk_widget_get_margin_top(g_velo_fullscreen.stack);
            g_velo_fullscreen.stack_margin_bottom = gtk_widget_get_margin_bottom(g_velo_fullscreen.stack);
            g_velo_fullscreen.stack_margin_start = gtk_widget_get_margin_start(g_velo_fullscreen.stack);
            g_velo_fullscreen.stack_margin_end = gtk_widget_get_margin_end(g_velo_fullscreen.stack);
            gtk_widget_set_margin_top(g_velo_fullscreen.stack, 0);
            gtk_widget_set_margin_bottom(g_velo_fullscreen.stack, 0);
            gtk_widget_set_margin_start(g_velo_fullscreen.stack, 0);
            gtk_widget_set_margin_end(g_velo_fullscreen.stack, 0);
            gtk_widget_set_vexpand(g_velo_fullscreen.stack, TRUE);
            gtk_widget_set_hexpand(g_velo_fullscreen.stack, TRUE);
        }
        if (g_velo_fullscreen.overlay) {
            g_velo_fullscreen.overlay_margin_top = gtk_widget_get_margin_top(g_velo_fullscreen.overlay);
            g_velo_fullscreen.overlay_margin_bottom = gtk_widget_get_margin_bottom(g_velo_fullscreen.overlay);
            g_velo_fullscreen.overlay_margin_start = gtk_widget_get_margin_start(g_velo_fullscreen.overlay);
            g_velo_fullscreen.overlay_margin_end = gtk_widget_get_margin_end(g_velo_fullscreen.overlay);
            gtk_widget_set_margin_top(g_velo_fullscreen.overlay, 0);
            gtk_widget_set_margin_bottom(g_velo_fullscreen.overlay, 0);
            gtk_widget_set_margin_start(g_velo_fullscreen.overlay, 0);
            gtk_widget_set_margin_end(g_velo_fullscreen.overlay, 0);
        }
        return;
    }

    if (!g_velo_fullscreen.active) return;
    g_velo_fullscreen.active = FALSE;
    if (g_velo_fullscreen.vbox) {
        gtk_box_set_spacing(GTK_BOX(g_velo_fullscreen.vbox), g_velo_fullscreen.vbox_spacing);
    }
    if (g_velo_fullscreen.stack) {
        gtk_widget_set_margin_top(g_velo_fullscreen.stack, g_velo_fullscreen.stack_margin_top);
        gtk_widget_set_margin_bottom(g_velo_fullscreen.stack, g_velo_fullscreen.stack_margin_bottom);
        gtk_widget_set_margin_start(g_velo_fullscreen.stack, g_velo_fullscreen.stack_margin_start);
        gtk_widget_set_margin_end(g_velo_fullscreen.stack, g_velo_fullscreen.stack_margin_end);
    }
    if (g_velo_fullscreen.overlay) {
        gtk_widget_set_margin_top(g_velo_fullscreen.overlay, g_velo_fullscreen.overlay_margin_top);
        gtk_widget_set_margin_bottom(g_velo_fullscreen.overlay, g_velo_fullscreen.overlay_margin_bottom);
        gtk_widget_set_margin_start(g_velo_fullscreen.overlay, g_velo_fullscreen.overlay_margin_start);
        gtk_widget_set_margin_end(g_velo_fullscreen.overlay, g_velo_fullscreen.overlay_margin_end);
    }
    if (g_velo_fullscreen.chrome) {
        gtk_widget_set_visible(g_velo_fullscreen.chrome, g_velo_fullscreen.chrome_was_visible);
    }
    if (g_velo_settings.panel && g_velo_fullscreen.settings_was_visible) {
        velo_settings_show(TRUE);
    }
}

static gboolean velo_on_enter_fullscreen(WebKitWebView *view, gpointer data) {
    (void)data;
    velo_set_fullscreen(TRUE);
    GtkWidget *toplevel = gtk_widget_get_toplevel(GTK_WIDGET(view));
    if (toplevel && GTK_IS_WINDOW(toplevel)) {
        gtk_window_fullscreen(GTK_WINDOW(toplevel));
    }
    return TRUE;
}

static gboolean velo_on_leave_fullscreen(WebKitWebView *view, gpointer data) {
    (void)data;
    GtkWidget *toplevel = gtk_widget_get_toplevel(GTK_WIDGET(view));
    if (toplevel && GTK_IS_WINDOW(toplevel)) {
        gtk_window_unfullscreen(GTK_WINDOW(toplevel));
    }
    velo_set_fullscreen(FALSE);
    return TRUE;
}

static gboolean velo_on_window_state_event(GtkWidget *widget, GdkEventWindowState *event, gpointer data) {
    (void)widget;
    (void)data;
    if (event && (event->changed_mask & GDK_WINDOW_STATE_FULLSCREEN)) {
        velo_set_fullscreen((event->new_window_state & GDK_WINDOW_STATE_FULLSCREEN) != 0);
    }
    return FALSE;
}

// velo_ensure_layout wraps the primary webview_go widget inside a vertical GtkBox:
//   [0] chrome_view (fixed height topbar + tabs, never overlapped by YouTube/SPAs)
//   [1] GtkStack    (flex-expanding viewport holding primary or per-tab WebKitWebViews)
// The GtkBox sits inside a GtkOverlay so the native Settings drawer floats above
// the page without changing the chrome height or pushing content down.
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
    if (!child || GTK_IS_OVERLAY(child) || GTK_IS_BOX(child)) {
        return;
    }

    GtkWidget *vbox = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
    GtkWidget *chrome = velo_create_tab_webview(0, chrome_bridge_js, chrome_init_js, debug_enabled);
    velo_connect_load_debug_signals(chrome, -1);
    velo_dbg("layout", "chrome view=%p height=%d", chrome, chrome_height > 0 ? chrome_height : 72);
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
    velo_dbg("layout", "primary view=%p (webview_go content, raw_tab=0)", child);

    gtk_box_pack_start(GTK_BOX(vbox), chrome, FALSE, FALSE, 0);
    gtk_box_pack_start(GTK_BOX(vbox), stack, TRUE, TRUE, 0);

    GtkWidget *overlay = gtk_overlay_new();
    gtk_container_add(GTK_CONTAINER(overlay), vbox);
    g_velo_fullscreen.overlay = overlay;
    g_velo_fullscreen.vbox = vbox;
    g_velo_fullscreen.chrome = chrome;
    g_velo_fullscreen.stack = stack;
    g_signal_connect(window, "window-state-event", G_CALLBACK(velo_on_window_state_event), NULL);
    velo_build_settings_panel(GTK_OVERLAY(overlay));
    g_signal_connect(overlay, "size-allocate", G_CALLBACK(velo_on_overlay_allocate), NULL);
    gtk_container_add(GTK_CONTAINER(window), overlay);

    if (chrome_html && chrome_html[0] != '\0') {
        velo_dbg("api", "LoadHtml view=%p tab=chrome bytes=%lu base=velo://chrome/", chrome, (unsigned long)strlen(chrome_html));
        webkit_web_view_load_html(WEBKIT_WEB_VIEW(chrome), chrome_html, "velo://chrome/");
    }

    gtk_widget_show(chrome);
    gtk_widget_show(child);
    gtk_widget_show(stack);
    gtk_widget_show(vbox);
    gtk_widget_show(overlay);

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

// velo_view_load_uri records the requested URI before loading so duplicate
// guards do not depend on webkit_web_view_get_uri(), which can still report
// the previous page while a provisional load is in progress.
static void velo_view_load_uri(GtkWidget *view, const char *uri) {
    if (!view || !uri) return;
    g_object_set_data_full(G_OBJECT(view), "velo-pending-uri", g_strdup(uri), g_free);
    webkit_web_view_load_uri(WEBKIT_WEB_VIEW(view), uri);
}

// velo_view_reload_or_load always starts a manual reload. It ignores the
// duplicate/loading guards: while a provisional load is in flight it restarts
// the pending/current URI directly, otherwise it reloads the current page or
// loads the fallback URI when the view is still blank.
static void velo_view_reload_or_load(GtkWidget *view, const char *fallback_uri) {
    if (!view) return;
    WebKitWebView *wv = WEBKIT_WEB_VIEW(view);
    const gchar *pending = (const gchar *)g_object_get_data(G_OBJECT(view), "velo-pending-uri");
    const gchar *current = webkit_web_view_get_uri(wv);
    gboolean loading = webkit_web_view_is_loading(wv) ? TRUE : FALSE;
    gboolean has_fallback = (fallback_uri && fallback_uri[0] && g_strcmp0(fallback_uri, "about:blank") != 0) ? TRUE : FALSE;

    if (loading) {
        const gchar *target = NULL;
        if (pending && pending[0] && g_strcmp0(pending, "about:blank") != 0) target = pending;
        else if (current && current[0] && g_strcmp0(current, "about:blank") != 0) target = current;
        else if (has_fallback) target = fallback_uri;
        if (target) {
            gchar *copy = g_strdup(target);
            velo_view_load_uri(view, copy);
            g_free(copy);
            return;
        }
    }
    if (current && current[0] && g_strcmp0(current, "about:blank") != 0) {
        webkit_web_view_reload(wv);
        return;
    }
    if (has_fallback) {
        velo_view_load_uri(view, fallback_uri);
    }
}

static void velo_view_stop_loading(GtkWidget *view) {
    if (!view) return;
    webkit_web_view_stop_loading(WEBKIT_WEB_VIEW(view));
}

static gboolean velo_view_is_loading(GtkWidget *view) {
    if (!view) return FALSE;
    return webkit_web_view_is_loading(WEBKIT_WEB_VIEW(view)) ? TRUE : FALSE;
}

static gboolean velo_view_is_loading_uri(GtkWidget *view, const char *uri) {
    if (!view || !uri) return FALSE;
    WebKitWebView *wv = WEBKIT_WEB_VIEW(view);
    if (!webkit_web_view_is_loading(wv)) return FALSE;
    const gchar *pending = (const gchar *)g_object_get_data(G_OBJECT(view), "velo-pending-uri");
    if (pending && g_strcmp0(pending, uri) == 0) return TRUE;
    const gchar *current = webkit_web_view_get_uri(wv);
    return (current && g_strcmp0(current, uri) == 0) ? TRUE : FALSE;
}

static void velo_view_eval_js(GtkWidget *view, const char *js) {
    if (!view || !js) return;
    webkit_web_view_evaluate_javascript(WEBKIT_WEB_VIEW(view), js, -1, NULL, NULL, NULL, NULL, NULL);
}

static gboolean velo_confirm_real_to_light(GtkWindow *parent,
                                           const char *title,
                                           const char *message,
                                           const char *ok_label,
                                           const char *cancel_label) {
    GtkWidget *dialog = gtk_message_dialog_new(parent,
        GTK_DIALOG_MODAL | GTK_DIALOG_DESTROY_WITH_PARENT,
        GTK_MESSAGE_WARNING,
        GTK_BUTTONS_NONE,
        "%s", message);
    if (!dialog) return FALSE;
    gtk_window_set_title(GTK_WINDOW(dialog), title ? title : "");
    gtk_dialog_add_button(GTK_DIALOG(dialog), cancel_label ? cancel_label : "Cancel", GTK_RESPONSE_CANCEL);
    gtk_dialog_add_button(GTK_DIALOG(dialog), ok_label ? ok_label : "OK", GTK_RESPONSE_OK);
    gtk_dialog_set_default_response(GTK_DIALOG(dialog), GTK_RESPONSE_CANCEL);
    gint response = gtk_dialog_run(GTK_DIALOG(dialog));
    gtk_widget_destroy(dialog);
    return response == GTK_RESPONSE_OK;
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

//export goVeloDebugLog
func goVeloDebugLog(tag *C.char, msg *C.char) {
	t := "c"
	if tag != nil {
		t = C.GoString(tag)
	}
	m := ""
	if msg != nil {
		m = C.GoString(msg)
	}
	veloDbg("[%s] %s", t, m)
}

//export goVeloResolveTabID
func goVeloResolveTabID(rawID C.int) C.int {
	owner := currentLinuxOwner()
	if owner == nil {
		return rawID
	}
	return C.int(owner.resolveDebugTabID(int(rawID)))
}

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

func currentLinuxOwner() *LinuxBackend {
	linuxBackendMu.RLock()
	owner := activeLinuxOwner
	linuxBackendMu.RUnlock()
	return owner
}

func cBool(v bool) C.gboolean {
	if v {
		return 1
	}
	return 0
}

//export goVeloSettingsMode
func goVeloSettingsMode(mode *C.char) {
	owner := currentLinuxOwner()
	if owner == nil || mode == nil {
		return
	}
	m := NormalizeTabMode(C.GoString(mode))
	owner.mu.Lock()
	owner.panelMode = m
	lang := owner.panelLang
	save := owner.panelSave
	owner.mu.Unlock()
	owner.sendSettingsMessage("klyoSetSettings", m, lang, save)
}

//export goVeloSettingsLang
func goVeloSettingsLang(lang *C.char) {
	owner := currentLinuxOwner()
	if owner == nil || lang == nil {
		return
	}
	l := NormalizeLanguage(C.GoString(lang))
	owner.mu.Lock()
	owner.panelLang = l
	mode := owner.panelMode
	save := owner.panelSave
	owner.mu.Unlock()
	owner.sendSettingsMessage("klyoSetSettings", mode, l, save)
}

//export goVeloSettingsSaveCheck
func goVeloSettingsSaveCheck(save C.gboolean) {
	owner := currentLinuxOwner()
	if owner == nil {
		return
	}
	v := save != 0
	owner.mu.Lock()
	owner.panelSave = v
	mode := owner.panelMode
	lang := owner.panelLang
	owner.mu.Unlock()
	owner.sendSettingsMessage("klyoSetSettings", mode, lang, v)
}

//export goVeloSettingsClose
func goVeloSettingsClose() {
	owner := currentLinuxOwner()
	if owner == nil {
		return
	}
	owner.sendSettingsMessage("klyoSetSettingsOpen", false)
}

//export goVeloSettingsCloseButton
func goVeloSettingsCloseButton() {
	owner := currentLinuxOwner()
	if owner == nil {
		return
	}
	// The footer button only closes the panel; each change already persisted
	// through SetSettings when it was made.
	owner.sendSettingsMessage("klyoSetSettingsOpen", false)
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

// LinuxBackend hosts Klyo Browser on Linux (GTK3 + WebKit2GTK 4.1) using a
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
	navSeq        map[string]uint64
	contentInitJS string
	chromeHTML    string
	chromeJS      string
	chromeHeight  int
	panelMode     string
	panelLang     string
	panelSave     bool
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
		navSeq:  make(map[string]uint64),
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
	veloDbg("backend: Init content_js_bytes=%d", len(contentJS))
	b.w.Init(contentJS)
	return nil
}

func (b *LinuxBackend) SetupChrome(chromeHTML string, chromeJS string, toolbarHeight int) {
	b.mu.Lock()
	b.chromeHTML = chromeHTML
	b.chromeJS = chromeJS
	b.chromeHeight = toolbarHeight
	b.mu.Unlock()
	veloDbg("backend: SetupChrome html_bytes=%d js_bytes=%d height=%d", len(chromeHTML), len(chromeJS), toolbarHeight)
}

func (b *LinuxBackend) nextNavSeqLocked(key string) uint64 {
	if b.navSeq == nil {
		b.navSeq = make(map[string]uint64)
	}
	b.navSeq[key]++
	return b.navSeq[key]
}

func (b *LinuxBackend) isLatestNav(key string, seq uint64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.navSeq[key] == seq
}

// loadPrimaryViewURI loads a URL in the primary webview_go view. It skips
// duplicate requests for the URL that is already loading so concurrent or
// repeated navigation cannot interrupt the main frame.
func (b *LinuxBackend) loadPrimaryViewURI(tabID int, targetURL string) {
	if isBlankURL(targetURL) {
		return
	}
	b.mu.Lock()
	primary := b.primaryView
	b.mu.Unlock()
	cURI := C.CString(targetURL)
	defer C.free(unsafe.Pointer(cURI))
	if primary != nil && C.velo_view_is_loading_uri(primary, cURI) != 0 {
		veloDbg("backend: LoadUri skipped duplicate tab=%d primary=true url=%s", tabID, targetURL)
		return
	}
	veloDbg("backend: LoadUri tab=%d primary=true url=%s", tabID, targetURL)
	if primary != nil {
		C.velo_view_load_uri(primary, cURI)
		return
	}
	b.w.Navigate(targetURL)
}

func (b *LinuxBackend) loadViewURI(tabID int, view *C.GtkWidget, targetURL string) {
	if view == nil || isBlankURL(targetURL) {
		return
	}
	cURI := C.CString(targetURL)
	defer C.free(unsafe.Pointer(cURI))
	if C.velo_view_is_loading_uri(view, cURI) != 0 {
		veloDbg("backend: LoadUri skipped duplicate tab=%d primary=false url=%s", tabID, targetURL)
		return
	}
	veloDbg("backend: LoadUri tab=%d primary=false url=%s", tabID, targetURL)
	C.velo_view_load_uri(view, cURI)
}

func (b *LinuxBackend) dispatchPrimaryLoad(seq uint64, tabID int, targetURL string) {
	b.w.Dispatch(func() {
		if !b.isLatestNav("primary", seq) {
			veloDbg("backend: LoadUri skipped stale tab=%d primary=true url=%s", tabID, targetURL)
			return
		}
		b.loadPrimaryViewURI(tabID, targetURL)
	})
}

// createSecondaryViewOnMain creates and registers a Real-mode tab WebView.
// It must run on the GTK main thread.
func (b *LinuxBackend) createSecondaryViewOnMain(tabID int) *C.GtkWidget {
	b.mu.Lock()
	if b.mode != TabModeReal || b.primaryTabID == tabID {
		b.mu.Unlock()
		return nil
	}
	if existing, ok := b.views[tabID]; ok && existing != nil {
		b.mu.Unlock()
		return existing
	}
	initJS := b.contentInitJS
	stack := b.stack
	debug := b.debug
	b.mu.Unlock()
	if stack == nil {
		return nil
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
	veloDbg("backend: EnsureTab create webview tab=%d debug=%t", tabID, debug)
	view := C.velo_create_tab_webview(C.int(tabID), cBridge, cInit, cDebug)
	C.velo_connect_view_signals(view, C.int(tabID))
	C.velo_stack_add_view(stack, view, cName)

	b.mu.Lock()
	b.views[tabID] = view
	b.mu.Unlock()
	return view
}

func (b *LinuxBackend) Start(tab *Tab) {
	if tab == nil {
		return
	}
	veloDbg("backend: Start tab=%d url=%s mode=%s", tab.ID, tab.URL, b.Mode())
	b.mu.Lock()
	b.primaryTabID = tab.ID
	b.activeTabID = tab.ID
	seq := b.nextNavSeqLocked("primary")
	b.mu.Unlock()
	b.ensureLayoutOnMain()
	b.showPrimary()
	b.dispatchPrimaryLoad(seq, tab.ID, tab.URL)
}

func (b *LinuxBackend) BindExistingTab(tab *Tab) {
	if tab == nil {
		return
	}
	veloDbg("backend: BindExistingTab tab=%d url=%s", tab.ID, tab.URL)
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
	key := tabWidgetName(tabID)
	veloDbg("backend: EnsureTab tab=%d url=%s", tabID, targetURL)
	b.mu.Lock()
	seq := b.nextNavSeqLocked(key)
	b.mu.Unlock()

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
			b.nextNavSeqLocked("primary")
			b.mu.Unlock()
			if !isBlankURL(targetURL) {
				b.loadPrimaryViewURI(tabID, targetURL)
			}
			return
		}
		b.mu.Unlock()

		view := b.createSecondaryViewOnMain(tabID)
		if view == nil || isBlankURL(targetURL) {
			return
		}
		if !b.isLatestNav(key, seq) {
			veloDbg("backend: LoadUri skipped stale tab=%d primary=false url=%s", tabID, targetURL)
			return
		}
		b.loadViewURI(tabID, view, targetURL)
	})
}

func (b *LinuxBackend) ActivateTab(tab *Tab, reloadIfNeeded bool) {
	if tab == nil {
		return
	}
	tabID := tab.ID
	tabURL := tab.URL
	if b.Mode() != TabModeReal {
		var seq uint64
		b.mu.Lock()
		b.primaryTabID = tabID
		b.activeTabID = tabID
		if reloadIfNeeded && !isBlankURL(tabURL) {
			seq = b.nextNavSeqLocked("primary")
		}
		b.mu.Unlock()
		b.w.Dispatch(func() {
			b.showPrimary()
			if reloadIfNeeded && !isBlankURL(tabURL) {
				if !b.isLatestNav("primary", seq) {
					veloDbg("backend: LoadUri skipped stale tab=%d primary=true url=%s", tabID, tabURL)
					return
				}
				b.loadPrimaryViewURI(tabID, tabURL)
			}
		})
		return
	}

	b.EnsureTab(tab)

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
	veloDbg("backend: CloseTab tab=%d", tabID)
	b.w.Dispatch(func() {
		b.mu.Lock()
		if b.primaryTabID == tabID {
			b.primaryTabID = 0
			if b.activeTabID == tabID {
				b.activeTabID = 0
			}
			b.nextNavSeqLocked("primary")
			b.mu.Unlock()
			// Do not navigate the primary view to about:blank here: the UI
			// immediately activates the replacement tab, and a reset load
			// would race with that tab's first load.
			return
		}

		view, ok := b.views[tabID]
		stack := b.stack
		if ok {
			delete(b.views, tabID)
		}
		b.nextNavSeqLocked(tabWidgetName(tabID))
		if b.activeTabID == tabID {
			b.activeTabID = 0
		}
		b.mu.Unlock()

		if ok && view != nil && stack != nil {
			if C.velo_view_is_loading(view) != 0 {
				veloDbg("backend: StopLoading tab=%d primary=false", tabID)
				C.velo_view_stop_loading(view)
			}
			C.velo_stack_remove_view(stack, view)
		}
	})
}

// StopLoading cancels an in-flight load (for example a redirect chain) on the
// target tab before Back/Forward navigates to a stable URL.
func (b *LinuxBackend) StopLoading(tabID int) {
	b.w.Dispatch(func() {
		b.mu.Lock()
		isPrimary := b.mode != TabModeReal || b.primaryTabID == tabID
		view := b.views[tabID]
		primary := b.primaryView
		b.mu.Unlock()

		target := view
		if isPrimary {
			target = primary
		}
		if target != nil && C.velo_view_is_loading(target) != 0 {
			veloDbg("backend: StopLoading tab=%d primary=%t", tabID, isPrimary)
			C.velo_view_stop_loading(target)
		}
	})
}

func (b *LinuxBackend) Navigate(tabID int, targetURL string) {
	// Capture the target WebView and mode before the async GTK dispatch so a
	// mode switch or tab change cannot redirect the load to another view.
	b.mu.Lock()
	modeAtCall := b.mode
	isPrimary := modeAtCall != TabModeReal || b.primaryTabID == tabID
	view := b.views[tabID]
	if modeAtCall != TabModeReal {
		b.primaryTabID = tabID
		b.activeTabID = tabID
	}
	key := "primary"
	if !isPrimary {
		key = tabWidgetName(tabID)
	}
	seq := b.nextNavSeqLocked(key)
	b.mu.Unlock()

	b.w.Dispatch(func() {
		if !b.isLatestNav(key, seq) {
			veloDbg("backend: LoadUri skipped stale tab=%d primary=%t url=%s", tabID, isPrimary, targetURL)
			return
		}
		if isPrimary {
			b.loadPrimaryViewURI(tabID, targetURL)
			return
		}
		target := view
		b.mu.Lock()
		current, ok := b.views[tabID]
		stillReal := b.mode == TabModeReal
		b.mu.Unlock()
		if target == nil {
			if !stillReal {
				return
			}
			target = b.createSecondaryViewOnMain(tabID)
		} else if !ok || current != target {
			veloDbg("backend: LoadUri skipped closed tab=%d url=%s", tabID, targetURL)
			return
		}
		if target != nil {
			b.loadViewURI(tabID, target, targetURL)
		}
	})
}

func (b *LinuxBackend) Reload(tabID int, fallbackURL string) {
	// Capture the target WebView now. Checking b.mode inside the queued GTK
	// callback would make every reload hit the primary/active view after
	// SetMode("light") has already run, reloading the active tab by mistake.
	b.mu.Lock()
	isPrimary := b.mode != TabModeReal || b.primaryTabID == tabID
	view := b.views[tabID]
	primary := b.primaryView
	b.mu.Unlock()
	veloDbg("backend: Reload tab=%d primary=%t fallback=%s", tabID, isPrimary, fallbackURL)

	if !isPrimary && view == nil {
		return
	}

	b.w.Dispatch(func() {
		// Manual reload is never skipped by the duplicate/loading guards.
		if isPrimary {
			if primary == nil {
				b.mu.Lock()
				primary = b.primaryView
				b.mu.Unlock()
			}
			if primary != nil {
				cFallback := C.CString(fallbackURL)
				defer C.free(unsafe.Pointer(cFallback))
				veloDbg("backend: Reload force tab=%d primary=true url=%s", tabID, fallbackURL)
				C.velo_view_reload_or_load(primary, cFallback)
				return
			}
			js := "if (!window.location.href || window.location.href === 'about:blank') { window.location.replace(" + quoteJSString(fallbackURL) + "); } else { window.location.reload(); }"
			b.w.Eval(js)
			return
		}
		if view != nil {
			cFallback := C.CString(fallbackURL)
			defer C.free(unsafe.Pointer(cFallback))
			veloDbg("backend: Reload force tab=%d primary=false url=%s", tabID, fallbackURL)
			C.velo_view_reload_or_load(view, cFallback)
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

type settingsPanelTexts struct {
	title, labelMode, modeLight, modeReal string
	hintLight, hintReal                  string
	labelLang, langPT, langEN            string
	saveLabel, saveButton, footer        string
}

func settingsPanelTextsFor(lang string) settingsPanelTexts {
	if NormalizeLanguage(lang) == LangEN {
		return settingsPanelTexts{
			title:      "Settings",
			labelMode:  "Tab Mode",
			modeLight:  "Light",
			modeReal:   "Real",
			hintLight:  "Single shared WebView with in-memory tabs and scroll restore. Minimal RAM usage.",
			hintReal:   "Independent WebKitWebView per tab (GtkStack): keeps DOM, JS, videos, forms, and scroll alive.",
			labelLang:  "Language",
			langPT:     "Português (PT)",
			langEN:     "English (EN)",
			            saveLabel:  "Include JSON persistence when saving",
            saveButton: "Close",
			footer:     "No telemetry · In-memory history only",
		}
	}
	return settingsPanelTexts{
		title:      "Definições",
		labelMode:  "Modo de separadores",
		modeLight:  "Leve",
		modeReal:   "Real",
		hintLight:  "Uma única WebView partilhada com separadores em memória e restauro de scroll. Consumo mínimo de RAM.",
		hintReal:   "WebKitWebView independente por separador (GtkStack): preserva DOM, JS, vídeos, formulários e scroll vivos.",
		labelLang:  "Idioma",
		langPT:     "Português (PT)",
		langEN:     "English (EN)",
		saveLabel:  "Incluir persistência JSON ao guardar",
		saveButton: "Fechar",
		footer:     "Sem telemetria · Histórico apenas em memória",
	}
}

// SetSettingsPanel shows or hides the native GtkOverlay Settings drawer and syncs
// its labels, selections, and PT/EN translations. It never resizes the chrome.
// ConfirmRealToLight shows a native modal warning before switching from Real
// to Light mode. It explains that other tabs reload and the active tab does not.
func (b *LinuxBackend) ConfirmRealToLight(lang string) bool {
	if b == nil || b.w == nil {
		return true
	}
	title := "Mudar para modo Leve"
	message := "As outras tabs abertas serão recarregadas. A tab atualmente selecionada não será recarregada. Continuar?"
	okLabel := "Continuar"
	cancelLabel := "Cancelar"
	if NormalizeLanguage(lang) == LangEN {
		title = "Switch to Light mode"
		message = "Other open tabs will be reloaded. The currently selected tab will not be reloaded. Continue?"
		okLabel = "Continue"
		cancelLabel = "Cancel"
	}
	cTitle := C.CString(title)
	cMessage := C.CString(message)
	cOK := C.CString(okLabel)
	cCancel := C.CString(cancelLabel)
	defer C.free(unsafe.Pointer(cTitle))
	defer C.free(unsafe.Pointer(cMessage))
	defer C.free(unsafe.Pointer(cOK))
	defer C.free(unsafe.Pointer(cCancel))
	parent := (*C.GtkWindow)(b.w.Window())
	return C.velo_confirm_real_to_light(parent, cTitle, cMessage, cOK, cCancel) != 0
}

func (b *LinuxBackend) SetSettingsPanel(open bool, lang string, mode string, save bool) {
	lang = NormalizeLanguage(lang)
	mode = NormalizeTabMode(mode)
	b.mu.Lock()
	b.panelLang = lang
	b.panelMode = mode
	b.panelSave = save
	b.mu.Unlock()

	t := settingsPanelTextsFor(lang)
	hint := t.hintLight
	if mode == TabModeReal {
		hint = t.hintReal
	}

	// All GTK widget updates must run on the GTK/WebKit main thread.
	b.w.Dispatch(func() {
		cTitle := C.CString(t.title)
		cLabelMode := C.CString(t.labelMode)
		cModeLight := C.CString(t.modeLight)
		cModeReal := C.CString(t.modeReal)
		cHint := C.CString(hint)
		cLabelLang := C.CString(t.labelLang)
		cLangPT := C.CString(t.langPT)
		cLangEN := C.CString(t.langEN)
		cSaveLabel := C.CString(t.saveLabel)
		cSaveBtn := C.CString(t.saveButton)
		cFooter := C.CString(t.footer)
		defer C.free(unsafe.Pointer(cTitle))
		defer C.free(unsafe.Pointer(cLabelMode))
		defer C.free(unsafe.Pointer(cModeLight))
		defer C.free(unsafe.Pointer(cModeReal))
		defer C.free(unsafe.Pointer(cHint))
		defer C.free(unsafe.Pointer(cLabelLang))
		defer C.free(unsafe.Pointer(cLangPT))
		defer C.free(unsafe.Pointer(cLangEN))
		defer C.free(unsafe.Pointer(cSaveLabel))
		defer C.free(unsafe.Pointer(cSaveBtn))
		defer C.free(unsafe.Pointer(cFooter))
		cMode := C.CString(mode)
		cLang := C.CString(lang)
		defer C.free(unsafe.Pointer(cMode))
		defer C.free(unsafe.Pointer(cLang))

		C.velo_settings_set_texts(cTitle, cLabelMode, cModeLight, cModeReal, cHint,
			cLabelLang, cLangPT, cLangEN, cSaveLabel, cSaveBtn, cFooter)
		C.velo_settings_set_state(cMode, cLang, cBool(save))
		C.velo_settings_show(cBool(open))

		// Sync the JS chrome state without notifying Go again (loop guard).
		js := fmt.Sprintf("if (window.__veloApplyNativeSettings) window.__veloApplyNativeSettings(%t);", open)
		b.mu.Lock()
		chrome := b.chromeView
		b.mu.Unlock()
		if chrome == nil {
			b.w.Eval(js)
		} else {
			cJS := C.CString(js)
			defer C.free(unsafe.Pointer(cJS))
			C.velo_view_eval_js(chrome, cJS)
		}
	})
}

func (b *LinuxBackend) sendSettingsMessage(method string, args ...interface{}) {
	if b.handler == nil {
		return
	}
	b.mu.Lock()
	tabID := b.activeTabID
	b.mu.Unlock()
	payload, err := json.Marshal(args)
	if err != nil {
		return
	}
	// Chrome-originated messages use tabID 0, which prevents tab switching from
	// issuing a second navigation to the shared WebView.
	_, _ = b.handler(tabID, method, string(payload))
}

func (b *LinuxBackend) SetTitle(title string) {
	if b.w == nil {
		return
	}
	b.w.Dispatch(func() {
		b.w.SetTitle(title)
	})
}

func (b *LinuxBackend) Dispatch(fn func()) {
	b.w.Dispatch(fn)
}

func (b *LinuxBackend) DispatchAsync(fn func()) {
	go b.w.Dispatch(fn)
}

func (b *LinuxBackend) ReleaseExtra() {
	b.w.Dispatch(func() {
		b.mu.Lock()
		stack := b.stack
		count := len(b.views)
		toRemove := make([]*C.GtkWidget, 0, len(b.views))
		for id, view := range b.views {
			if view != nil {
				toRemove = append(toRemove, view)
			}
			b.nextNavSeqLocked(tabWidgetName(id))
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
		veloDbg("backend: ReleaseExtra removed_views=%d", count)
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
	veloDbg("backend: ensureLayoutOnMain chrome=%p stack=%p primary=%p", chrome, stack, primary)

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

func (b *LinuxBackend) resolveDebugTabID(rawID int) int {
	if rawID < 0 {
		return -1
	}
	return b.resolveTabID(rawID)
}

func (b *LinuxBackend) resolveTabID(rawID int) int {
	if rawID > 0 {
		return rawID
	}
	b.mu.Lock()
	id := b.primaryTabID
	if b.mode != TabModeReal && b.activeTabID > 0 {
		id = b.activeTabID
	}
	if id == 0 {
		id = b.activeTabID
	}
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
	_, _ = b.handler(tabID, "klyoRecordURL", string(args))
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
	_, _ = b.handler(tabID, "klyoUpdateTitle", string(args))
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
        window.webkit.messageHandlers.klyoTab.postMessage(JSON.stringify({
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
    "klyoNavigate", "klyoBack", "klyoForward", "klyoReload", "klyoHome",
    "klyoUpdateTitle", "klyoRecordURL", "klyoGetCurrentURL", "klyoGetNavState",
    "klyoNewTab", "klyoCloseTab", "klyoSwitchTab", "klyoNextTab", "klyoPrevTab",
    "klyoSetSettings", "klyoSetSettingsOpen", "klyoFocusAddressBar", "klyoRecordScroll"
  ].forEach(function (name) {
    window[name] = function () {
      return call(name, Array.prototype.slice.call(arguments));
    };
  });
})();`, tabID)
}
