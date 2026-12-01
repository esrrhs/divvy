package server

import (
	"embed"
	"io/fs"
)

// uiFS holds the built-in desktop UI shown by the WebView2 window
// and by browser mode (`-web`).
//
//go:embed ui/*
var uiFS embed.FS

// defaultStaticFS serves the UI tree rooted at the ui folder.
func defaultStaticFS() fs.FS {
	sub, err := fs.Sub(uiFS, "ui")
	if err != nil {
		// embed paths are compile-time constants; this cannot fail.
		panic(err)
	}
	return sub
}
