package render

import (
	"testing"

	"github.com/channyeintun/pos/web"
)

// Every page is compiled at start-up, once per locale, so a template that
// references a partial nobody defined or a function nobody registered stops the
// binary before it serves a request. That is the right behaviour on the counter
// and a poor way to find out during development, which is what this is for.
func TestEveryTemplateCompiles(t *testing.T) {
	fsys, err := web.Templates(false)
	if err != nil {
		t.Fatalf("template tree: %v", err)
	}
	if _, err := New(fsys, false); err != nil {
		t.Fatalf("compile templates: %v", err)
	}
}
