package server

import (
	"embed"
	"io/fs"
)

// placeholderFS holds the built-in homepage shown by the desktop window
// and browser mode.
//
//go:embed placeholder/index.html
var placeholderFS embed.FS

// defaultStaticFS serves the placeholder tree rooted at its own folder.
func defaultStaticFS() fs.FS {
	sub, err := fs.Sub(placeholderFS, "placeholder")
	if err != nil {
		// embed paths are compile-time constants; this cannot fail.
		panic(err)
	}
	return sub
}
