//go:build !linux || !cgo

package main

import webview "github.com/webview/webview_go"

// NewTabBackend falls back to the single-WebView LightBackend on platforms
// where the GTK3 GtkBox + GtkStack backend is unavailable.
func NewTabBackend(w webview.WebView, _ string, _ bool, _ TabMessageHandler) TabBackend {
	return NewLightBackend(w)
}
