//go:build linux && cgo

package main

/*
#cgo linux pkg-config: gtk+-3.0 webkit2gtk-4.1
#include <gtk/gtk.h>
#include <webkit2/webkit2.h>
#include <stdlib.h>
#include <string.h>

extern void goVeloTabScriptMessage(int tabID, char *jsonMsg);
extern void goVeloWebViewURIChanged(int tabID, char *uri);
extern void goVeloWebViewTitleChanged(int tabID, char *title, char *uri);
extern void goVeloSettingsMode(char *mode);
extern void goVeloSettingsLang(char *lang);
extern void goVeloSettingsSaveCheck(gboolean save);
extern void goVeloSettingsClose(void);
extern void goVeloSettingsCloseButton(void);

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

typedef struct {
    GtkWidget *panel;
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
        ".velo-settings-panel button.velo-settings-check:checked { background-image: none; color: #f3f4f6; }\n",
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
    gtk_widget_set_visible(g_velo_settings.panel, visible);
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

    GtkWidget *overlay = gtk_overlay_new();
    gtk_container_add(GTK_CONTAINER(overlay), vbox);
    velo_build_settings_panel(GTK_OVERLAY(overlay));
    g_signal_connect(overlay, "size-allocate", G_CALLBACK(velo_on_overlay_allocate), NULL);
    gtk_container_add(GTK_CONTAINER(window), overlay);

    if (chrome_html && chrome_html[0] != '\0') {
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
	owner.sendSettingsMessage("veloSetSettings", m, lang, save)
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
	owner.sendSettingsMessage("veloSetSettings", mode, l, save)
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
	owner.sendSettingsMessage("veloSetSettings", mode, lang, v)
}

//export goVeloSettingsClose
func goVeloSettingsClose() {
	owner := currentLinuxOwner()
	if owner == nil {
		return
	}
	owner.sendSettingsMessage("veloSetSettingsOpen", false)
}

//export goVeloSettingsCloseButton
func goVeloSettingsCloseButton() {
	owner := currentLinuxOwner()
	if owner == nil {
		return
	}
	// The footer button only closes the panel; each change already persisted
	// through SetSettings when it was made.
	owner.sendSettingsMessage("veloSetSettingsOpen", false)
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
	tabURL := tab.URL
	if b.Mode() != TabModeReal {
		b.mu.Lock()
		b.primaryTabID = tab.ID
		b.activeTabID = tab.ID
		b.mu.Unlock()
		b.w.Dispatch(func() {
			b.showPrimary()
			if reloadIfNeeded {
				if !isBlankURL(tabURL) {
					b.w.Navigate(tabURL)
				}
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
