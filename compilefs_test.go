package slint_test

import (
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	slint "github.com/rileylov/go-slint"
)

// TestCompileFSInSourceDir: an app shows the markup it embeds, wherever it is started. The
// compiler looks in the working directory by itself, so an app started beside its own
// sources used to show those.
func TestCompileFSInSourceDir(t *testing.T) {
	lockSlint(t)
	card := func(from string) []byte {
		return []byte(`import { Base } from "base.slint"; export component Card inherits Base { out property <string> from: "` + from + `, " + root.base; }`)
	}
	base := func(from string) []byte {
		return []byte(`export component Base { out property <string> base: "` + from + `"; }`)
	}
	fsys := fstest.MapFS{
		"app.slint": {Data: []byte(`
			import { Card } from "parts/card.slint";
			export component App inherits Window { out property <string> from: card.from; card := Card {} }`)},
		"parts/card.slint": {Data: card("embedded")},
		"parts/base.slint": {Data: base("embedded")},
	}

	dir := t.TempDir()
	write := func(name string, data []byte) {
		file := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("parts/card.slint", card("disk"))
	write("parts/base.slint", base("disk"))
	home, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(home)

	c, err := slint.CompileFS(fsys, "app.slint", slint.WithStyle("fluent"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	app, err := c.Create("App")
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if got, err := app.Get("from"); err != nil || got != "embedded, embedded" {
		t.Errorf("the markup comes from: %v (%v)", got, err)
	}
}
