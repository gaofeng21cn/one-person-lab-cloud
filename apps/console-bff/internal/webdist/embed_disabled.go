//go:build !embed_console_ui

package webdist

import "io/fs"

// EmbeddedFS is nil for source builds. The BFF then uses its configured or
// development directory fallback.
func EmbeddedFS() fs.FS { return nil }
