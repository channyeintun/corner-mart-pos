// Package web embeds the templates and static assets into the binary so the
// whole application ships as a single file.
package web

import (
	"embed"
	"io/fs"
	"os"
	"path/filepath"
)

//go:embed templates static
var embedded embed.FS

// Templates returns the template tree. In dev mode it reads from disk so edits
// appear on the next request.
func Templates(dev bool) (fs.FS, error) {
	if dev {
		if dir, ok := sourceDir(); ok {
			return os.DirFS(dir), nil
		}
	}
	return embedded, nil
}

// Assets returns the static file tree rooted at "static".
func Assets(dev bool) (fs.FS, error) {
	if dev {
		if dir, ok := sourceDir(); ok {
			return os.DirFS(filepath.Join(dir, "static")), nil
		}
	}
	return fs.Sub(embedded, "static")
}

// sourceDir locates the on-disk web directory when running from a checkout.
func sourceDir() (string, bool) {
	candidates := []string{"web", filepath.Join("..", "..", "web")}
	for _, dir := range candidates {
		if info, err := os.Stat(filepath.Join(dir, "templates")); err == nil && info.IsDir() {
			return dir, true
		}
	}
	return "", false
}
