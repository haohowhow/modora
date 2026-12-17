//go:build !embed_webui

// Package webui optionally embeds the compiled Vue frontend assets.
package webui

import "io/fs"

// Assets returns the embedded frontend filesystem when built with -tags embed_webui.
// In development and Go-only test builds, it returns (nil, false).
func Assets() (fs.FS, bool) {
	return nil, false
}
