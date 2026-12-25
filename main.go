package main

import (
	"log"

	webview "github.com/webview/webview_go"
)

func main() {
	cfg := DefaultConfig()
	LoadSettings(&cfg)

	w := webview.New(cfg.Debug)
	if w == nil {
		log.Fatal("failed to initialize webview window")
	}
	defer w.Destroy()

	w.SetTitle(cfg.AppName)
	w.SetSize(cfg.WindowWidth, cfg.WindowHeight, webview.HintNone)
	w.SetSize(cfg.MinWidth, cfg.MinHeight, webview.HintMin)

	ui := NewUI(w, cfg)
	if err := ui.Setup(); err != nil {
		log.Fatalf("failed to setup browser UI: %v", err)
	}

	ui.Start()
	w.Run()
}
