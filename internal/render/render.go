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

	"github.com/channyeintun/pos/internal/i18n"
)

// Renderer holds one compiled template set per page, per locale.
//
// Compiling per locale costs one clone of each page per language and buys
// templates that can call {{t "key"}} anywhere — including inside a range,
// where a translator carried on the data would need $ to reach.
type Renderer struct {
	fsys fs.FS
	dev  bool

	mu    sync.RWMutex
	pages map[i18n.Locale]map[string]*template.Template
}

// New compiles every page in fsys, once per shipped locale. When dev is true
// the templates are recompiled on each render so edits show up without a
// restart.
func New(fsys fs.FS, dev bool) (*Renderer, error) {
	r := &Renderer{fsys: fsys, dev: dev}
	if err := r.load(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Renderer) load() error {
	shared, err := fs.Glob(r.fsys, "templates/*.html")
	if err != nil {
		return fmt.Errorf("glob layouts: %w", err)
	}
	partials, err := fs.Glob(r.fsys, "templates/partials/*.html")
	if err != nil {
		return fmt.Errorf("glob partials: %w", err)
	}
	pageFiles, err := fs.Glob(r.fsys, "templates/pages/*.html")
	if err != nil {
		return fmt.Errorf("glob pages: %w", err)
	}

	sets := make(map[i18n.Locale]map[string]*template.Template, len(i18n.Locales()))
	for _, loc := range i18n.Locales() {
		base := template.New("base").Funcs(funcs(i18n.For(loc)))
		if len(shared)+len(partials) > 0 {
			if base, err = base.ParseFS(r.fsys, append(shared, partials...)...); err != nil {
				return fmt.Errorf("parse shared templates (%s): %w", loc, err)
			}
		}

		pages := make(map[string]*template.Template, len(pageFiles))
		for _, file := range pageFiles {
			clone, err := base.Clone()
			if err != nil {
				return fmt.Errorf("clone base for %s (%s): %w", file, loc, err)
			}
			if _, err := clone.ParseFS(r.fsys, file); err != nil {
				return fmt.Errorf("parse page %s (%s): %w", file, loc, err)
			}
			pages[strings.TrimSuffix(path.Base(file), ".html")] = clone
		}
		sets[loc] = pages
	}

	r.mu.Lock()
	r.pages = sets
	r.mu.Unlock()
	return nil
}

// lookup returns the template set for a page in a locale, reloading first in
// dev mode. An unknown locale falls back to the default rather than failing the
// request: a bad cookie should not take the till down.
func (r *Renderer) lookup(loc i18n.Locale, page string) (*template.Template, error) {
	if r.dev {
		if err := r.load(); err != nil {
			return nil, err
		}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	pages, ok := r.pages[loc]
	if !ok {
		pages = r.pages[i18n.Default]
	}
	t, ok := pages[page]
	if !ok {
		return nil, fmt.Errorf("render: unknown page %q", page)
	}
	return t, nil
}

// localeOf reads the locale the request was resolved to. Handlers put it on the
// data map in one shared place (server.view), so every page and every fragment
// composed from the same map renders in the same language.
func localeOf(data any) i18n.Locale {
	m, ok := data.(map[string]any)
	if !ok {
		return i18n.Default
	}
	switch v := m["Locale"].(type) {
	case i18n.Locale:
		return v
	case string:
		loc, _ := i18n.Parse(v)
		return loc
	}
	return i18n.Default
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
	t, err := r.lookup(localeOf(data), page)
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
	t, err := r.lookup(localeOf(data), page)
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
