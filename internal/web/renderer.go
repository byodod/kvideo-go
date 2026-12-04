// Package web renders the server-side UI and embeds all static assets so the
// binary is fully self-contained.
package web

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"time"
)

//go:embed templates/*.html static/*
var content embed.FS

var pageNames = []string{"home", "search", "detail", "player", "iptv", "settings", "login", "health", "library", "premium"}

// Renderer holds one template set per page (layout + page body).
type Renderer struct {
	pages map[string]*template.Template
}

// New parses every page template.
func New() (*Renderer, error) {
	r := &Renderer{pages: map[string]*template.Template{}}
	funcs := template.FuncMap{
		"year": func() int { return time.Now().Year() },
		"json": func(v any) template.JS {
			b, err := json.Marshal(v)
			if err != nil {
				return template.JS("null")
			}
			return template.JS(b)
		},
		"list": func(n int) []int {
			out := make([]int, n)
			for i := range out {
				out[i] = i
			}
			return out
		},
		"initial": func(s string) string {
			if s == "" {
				return "?"
			}
			return strings.ToUpper(string([]rune(s)[0]))
		},
	}
	for _, name := range pageNames {
		t, err := template.New(name).Funcs(funcs).ParseFS(content, "templates/layout.html", "templates/"+name+".html")
		if err != nil {
			return nil, fmt.Errorf("parse template %s: %w", name, err)
		}
		r.pages[name] = t
	}
	return r, nil
}

// Render executes the named page with data.
func (r *Renderer) Render(w io.Writer, page string, data any) error {
	t, ok := r.pages[page]
	if !ok {
		return fmt.Errorf("unknown page %q", page)
	}
	return t.ExecuteTemplate(w, "layout", data)
}

// Static serves embedded assets.
func (r *Renderer) Static() http.Handler {
	sub, err := fs.Sub(content, "static")
	if err != nil {
		return http.NotFoundHandler()
	}
	return http.FileServer(http.FS(sub))
}

// HasStatic reports whether a file exists in the embedded static dir.
func HasStatic(name string) bool {
	_, err := fs.Stat(content, "static/"+name)
	return err == nil
}




