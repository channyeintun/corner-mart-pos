// Package render turns the embedded templates into HTML.
//
// Every page file defines a "content" block. A page template set is the shared
// layout plus every partial plus one page file, so the exact same handler can
// serve a full document (execute "layout") or just the swapped region (execute
// "content" or any partial) depending on whether htmx made the request.
package render

import (
	"bytes"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"sync"
)

// Renderer holds one compiled template set per page.
type Renderer struct {
	fsys  fs.FS
	dev   bool
	funcs template.FuncMap

	mu    sync.RWMutex
	pages map[string]*template.Template
}

// New compiles every page in fsys. When dev is true the templates are
// recompiled on each render so edits show up without a restart.
func New(fsys fs.FS, dev bool) (*Renderer, error) {
	r := &Renderer{fsys: fsys, dev: dev, funcs: funcs()}
	if err := r.load(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Renderer) load() error {
	base := template.New("base").Funcs(r.funcs)

	shared, err := fs.Glob(r.fsys, "templates/*.html")
	if err != nil {
		return fmt.Errorf("glob layouts: %w", err)
	}
	partials, err := fs.Glob(r.fsys, "templates/partials/*.html")
	if err != nil {
		return fmt.Errorf("glob partials: %w", err)
	}
	if len(shared)+len(partials) > 0 {
		if base, err = base.ParseFS(r.fsys, append(shared, partials...)...); err != nil {
			return fmt.Errorf("parse shared templates: %w", err)
		}
	}

	pageFiles, err := fs.Glob(r.fsys, "templates/pages/*.html")
	if err != nil {
		return fmt.Errorf("glob pages: %w", err)
	}

	pages := make(map[string]*template.Template, len(pageFiles))
	for _, file := range pageFiles {
		clone, err := base.Clone()
		if err != nil {
			return fmt.Errorf("clone base for %s: %w", file, err)
		}
		if _, err := clone.ParseFS(r.fsys, file); err != nil {
			return fmt.Errorf("parse page %s: %w", file, err)
		}
		name := strings.TrimSuffix(path.Base(file), ".html")
		pages[name] = clone
	}

	r.mu.Lock()
	r.pages = pages
	r.mu.Unlock()
	return nil
}

// lookup returns the template set for a page, reloading first in dev mode.
func (r *Renderer) lookup(page string) (*template.Template, error) {
	if r.dev {
		if err := r.load(); err != nil {
			return nil, err
		}
	}
	r.mu.RLock()
	t, ok := r.pages[page]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("render: unknown page %q", page)
	}
	return t, nil
}

// Page writes a full HTML document for the named page.
func (r *Renderer) Page(w http.ResponseWriter, status int, page string, data any) error {
	return r.execute(w, status, page, "layout", data)
}

// Fragment writes a single named template from the page's set. Use it for htmx
// swaps: "content" for the main region, or any partial by name.
func (r *Renderer) Fragment(w http.ResponseWriter, status int, page, name string, data any) error {
	return r.execute(w, status, page, name, data)
}

// FragmentHTML renders a named template to a string, for composing
// out-of-band swaps into a larger response.
func (r *Renderer) FragmentHTML(page, name string, data any) (template.HTML, error) {
	t, err := r.lookup(page)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, name, data); err != nil {
		return "", fmt.Errorf("render %s/%s: %w", page, name, err)
	}
	return template.HTML(buf.String()), nil
}

// execute renders into a buffer first so a template error never leaves a
// half-written response on the wire.
func (r *Renderer) execute(w http.ResponseWriter, status int, page, name string, data any) error {
	t, err := r.lookup(page)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, name, data); err != nil {
		return fmt.Errorf("render %s/%s: %w", page, name, err)
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, err = buf.WriteTo(w)
	return err
}
