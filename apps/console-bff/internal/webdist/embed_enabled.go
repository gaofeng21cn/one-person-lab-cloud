//go:build embed_console_ui

package webdist

import (
	"embed"
	"io/fs"
)

// The release Docker build copies the Vite output into this directory before
// compiling the binary. Keeping the embedded root behind a build tag lets the
// normal source build run without a JavaScript toolchain or generated assets.
//
//go:embed all:dist
var embedded embed.FS

// EmbeddedFS returns the Console UI with the dist prefix removed.
func EmbeddedFS() fs.FS {
	root, err := fs.Sub(embedded, "dist")
	if err != nil {
		return nil
	}
	return root
}
