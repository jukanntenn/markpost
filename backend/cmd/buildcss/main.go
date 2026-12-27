// Package main implements the static asset build helper.
//
// It reads templates/post.css, templates/email.js and templates/markpost.svg,
// minifies the code among them with tdewolff/minify, content-addresses each
// result with xxhash64, writes the fingerprinted assets to internal/web, and
// generates internal/web/csshash.go, jshash.go and iconhash.go (which go:embed
// the assets and expose CSSHash, JSHash and IconHash) so the templates can
// reference /static/post.<hash>.css, /static/email.<hash>.js and
// /static/markpost.<hash>.svg, and the handler can serve the embedded bytes
// with a one-year immutable Cache-Control. The mark is the one
// frontend/src/app/icon.svg carries.
//
// Invoke via `go generate ./internal/web` from the backend module root.
package main

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cespare/xxhash/v2"
	"github.com/tdewolff/minify/v2"
	mincss "github.com/tdewolff/minify/v2/css"
	minjs "github.com/tdewolff/minify/v2/js"
)

const (
	moduleRootNote = "run from the backend module root: go generate ./internal/web"
)

func die(format string, args ...any) {
	log.Fatalf("buildcss: "+format, args...)
}

func main() {
	root, err := findModuleRoot()
	if err != nil {
		die("%v (%s)", err, moduleRootNote)
	}

	webDir := filepath.Join(root, "internal", "web")
	if err := os.MkdirAll(webDir, 0o755); err != nil {
		die("create web dir: %v", err)
	}

	var built []builtAsset
	current := make([]string, 0, 3)
	for _, a := range []asset{
		{
			name:      "css",
			noun:      "CSS",
			source:    filepath.Join("templates", "post.css"),
			fileStem:  "post",
			ext:       ".css",
			minify:    minifyCSS,
			goVar:     "CSS",
			goPackage: "css",
		},
		{
			name:      "js",
			noun:      "JavaScript",
			source:    filepath.Join("templates", "email.js"),
			fileStem:  "email",
			ext:       ".js",
			minify:    minifyJS,
			goVar:     "JS",
			goPackage: "js",
		},
		{
			name:      "icon",
			noun:      "icon",
			source:    filepath.Join("templates", "markpost.svg"),
			fileStem:  "markpost",
			ext:       ".svg",
			minify:    asIs,
			goVar:     "Icon",
			goPackage: "icon",
		},
	} {
		b, err := buildAsset(root, a)
		if err != nil {
			die("%v", err)
		}
		built = append(built, b)
		current = append(current, filepath.Base(b.file))
	}

	removed := removeStaleAssets(webDir, current...)

	for _, a := range built {
		if err := writeHashGo(webDir, a); err != nil {
			die("write %s: %v", a.goFile, err)
		}
		rel, _ := filepath.Rel(root, a.file)
		fmt.Printf("buildcss: wrote %s (%d bytes, hash %s)\n", filepath.ToSlash(rel), len(a.content), a.hash)
	}
	if removed > 0 {
		fmt.Printf("buildcss: removed %d stale asset(s)\n", removed)
	}
}

// asset describes a static asset: its source under the module root, the name
// it is served and embedded under, and how it is minified.
type asset struct {
	// name is the lowercase name build messages use, noun how the generated
	// Go file names the asset, and goPackage the lowercase prefix of its
	// embedded bytes variable.
	name      string
	noun      string
	source    string
	fileStem  string
	ext       string
	minify    func(string) ([]byte, error)
	goVar     string
	goPackage string
}

// builtAsset is an asset after minification.
type builtAsset struct {
	asset
	file    string
	content []byte
	hash    string
	goFile  string
}

func buildAsset(root string, a asset) (builtAsset, error) {
	source, err := os.ReadFile(filepath.Join(root, a.source))
	if err != nil {
		return builtAsset{}, fmt.Errorf("read %s source %s: %w", a.name, a.source, err)
	}
	content, err := a.minify(strings.TrimSpace(string(source)))
	if err != nil {
		return builtAsset{}, fmt.Errorf("minify %s: %w", a.name, err)
	}
	// Trailing newline for POSIX file convention; included in the hash so the
	// exposed hash matches the embedded bytes exactly.
	content = append(content, '\n')

	hash := fmt.Sprintf("%016x", xxhash.Sum64String(string(content)))
	webDir := filepath.Join(root, "internal", "web")
	file := filepath.Join(webDir, a.fileStem+"."+hash+a.ext)
	if err := os.WriteFile(file, content, 0o644); err != nil {
		return builtAsset{}, fmt.Errorf("write %s asset: %w", a.name, err)
	}
	return builtAsset{asset: a, file: file, content: content, hash: hash, goFile: strings.ToLower(a.goVar) + "hash.go"}, nil
}

func minifyJS(js string) ([]byte, error) {
	m := minify.New()
	m.AddFunc("text/javascript", minjs.Minify)
	var buf bytes.Buffer
	if err := m.Minify("text/javascript", &buf, strings.NewReader(js)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func minifyCSS(css string) ([]byte, error) {
	m := minify.New()
	m.AddFunc("text/css", mincss.Minify)
	var buf bytes.Buffer
	if err := m.Minify("text/css", &buf, strings.NewReader(css)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// asIs keeps an asset that is not code exactly as its source spells it.
func asIs(source string) ([]byte, error) {
	return []byte(source), nil
}

// removeStaleAssets deletes any asset in webDir that no current hash names
// (post.*.css, email.*.js, markpost.*.svg), so content-address renames don't
// leave orphaned old-hash files behind.
func removeStaleAssets(webDir string, current ...string) int {
	entries, err := os.ReadDir(webDir)
	if err != nil {
		die("read web dir for stale cleanup: %v", err)
	}
	named := [][2]string{{"post.", ".css"}, {"email.", ".js"}, {"markpost.", ".svg"}}
	stale := func(name string) bool {
		for _, n := range named {
			if strings.HasPrefix(name, n[0]) && strings.HasSuffix(name, n[1]) {
				return !slices.Contains(current, name)
			}
		}
		return false
	}
	removed := 0
	for _, e := range entries {
		name := e.Name()
		if !stale(name) {
			continue
		}
		if err := os.Remove(filepath.Join(webDir, name)); err != nil {
			die("remove stale asset %s: %v", name, err)
		}
		removed++
	}
	return removed
}

func findModuleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("could not locate go.mod walking up from %s", dir)
		}
		dir = parent
	}
}

// writeHashGo generates the Go file embedding an asset and exposing its hash.
func writeHashGo(webDir string, a builtAsset) error {
	fileName := filepath.Base(a.file)
	content := fmt.Sprintf(`// Code generated by buildcss; DO NOT EDIT.

// Package web exposes build-time, content-addressed static assets and build
// metadata for the rendered HTML shell. The %[2]s asset is prepared at build
// time (see cmd/buildcss), go:embedded into the binary, and served at a
// content-hashed URL so it can be cached with Cache-Control: immutable.
package web

import _ "embed"

// %[1]vHash is the xxhash64 of the %[2]s as embedded, used in the asset URL
// (/static/%[5]s.<%[1]vHash>%[6]s) for cache busting.
var %[1]vHash = %[7]q

//go:embed %[3]s
var %[4]vBytes []byte

// %[1]vBytes returns the %[2]s asset bytes.
func %[1]vBytes() []byte { return %[4]vBytes }
`, a.goVar, a.noun, fileName, a.goPackage, a.fileStem, a.ext, a.hash)

	return os.WriteFile(filepath.Join(webDir, a.goFile), []byte(content), 0o644)
}
