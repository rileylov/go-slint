package slint_test

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	slint "github.com/rileylov/go-slint"
	"github.com/rileylov/go-slint/slintsys"
)

// precompileUI has some of everything that has to come through: an import of an import,
// an image, a global, a struct, a model, a callback with arguments, states and a
// ready-made widget.
func precompileUI(t *testing.T) fstest.MapFS {
	t.Helper()
	return fstest.MapFS{
		"app.slint": {Data: []byte(`
			import { Button } from "std-widgets.slint";
			import { Card, Theme } from "parts/card.slint";
			export { Theme }
			export struct Point { x: int, y: int }
			export component App inherits Window {
				width: 320px;
				height: 200px;
				background: Theme.back;
				in property <[Point]> points: [{ x: 1, y: 2 }, { x: 3, y: 4 }];
				in-out property <int> count: 7;
				out property <int> sum: points[0].x + points[1].y + count;
				out property <image> pic: @image-url("icons/dot.png");
				callback add(int, string) -> int;
				// What the layout makes of it all, text and widget included.
				out property <[length]> laid-out: [card.width, card.height, button.y, button.height, button.min-width];
				VerticalLayout {
					card := Card { title: "one"; }
					button := Button { text: @tr("Press {}", count); }
					for p in points: Text { text: p.x + ", " + p.y; color: Theme.ink; }
				}
			}`)},
		"parts/card.slint": {Data: []byte(`
			import { Theme } from "theme.slint";
			export { Theme }
			export component Card inherits Rectangle {
				in property <string> title;
				height: 40px;
				background: Theme.ink.with-alpha(20%);
				border-radius: 8px;
				Text { text: title; }
			}`)},
		"parts/theme.slint": {Data: []byte(`
			export global Theme {
				in-out property <brush> back: #fdf6e3;
				in-out property <color> ink: #073642;
				pure callback name() -> string;
				name => { "light" }
			}`)},
		"icons/dot.png": {Data: pngBytes(t, 13, 7)},
	}
}

func needsPrecompile(t *testing.T) {
	t.Helper()
	if slintsys.PrecompiledFormat() == "" {
		t.Skip("this libgoslint was built without the precompile feature")
	}
}

func fluent(more ...slint.Option) []slint.Option {
	return append([]slint.Option{slint.WithStyle("fluent")}, more...)
}

func precompile(t *testing.T, fsys fstest.MapFS, opts ...slint.Option) []byte {
	t.Helper()
	needsPrecompile(t)
	data, err := slint.Precompile(fsys, "app.slint", opts...)
	if err != nil {
		t.Fatalf("Precompile: %v", err)
	}
	return data
}

// TestLoadPrecompiled: the app that is read is the app that is compiled, in what it shows
// and in what it takes.
func TestLoadPrecompiled(t *testing.T) {
	lockSlint(t)
	fsys := precompileUI(t)
	data := precompile(t, fsys, fluent()...)
	if again := precompile(t, fsys, fluent()...); !bytes.Equal(data, again) {
		t.Error("the same markup gives other bytes each time: they would change in every build")
	}

	compiled, err := slint.CompileFS(fsys, "app.slint", fluent()...)
	if err != nil {
		t.Fatal(err)
	}
	defer compiled.Close()
	read, err := slint.LoadPrecompiled(data, fsys, "app.slint", fluent()...)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	if compiled.Precompiled() || !read.Precompiled() {
		t.Fatalf("Precompiled: %v for the compiled one, %v for the one that was read", compiled.Precompiled(), read.Precompiled())
	}
	if a, b := compiled.ComponentNames(), read.ComponentNames(); !reflect.DeepEqual(a, b) {
		t.Errorf("components: compiled %v, read %v", a, b)
	}

	// Everything an app does with an instance, with what comes of it.
	use := func(c *slint.Compilation) (got []any) {
		t.Helper()
		app, err := c.Create("App")
		if err != nil {
			t.Fatal(err)
		}
		defer app.Close()
		note := func(v any, err error) {
			if err != nil {
				v = err.Error()
			}
			if img, ok := v.(*slint.Image); ok {
				w, h := img.Size()
				v = [2]int{int(w), int(h)}
			}
			got = append(got, v)
		}
		note(app.Get("sum"))
		note(app.Get("pic"))
		note(app.Get("points"))
		note(app.Get("laid-out"))
		note(nil, app.Set("count", 40))
		note(app.Get("sum"))
		note(nil, app.Set("count", "forty"))
		note(nil, app.Set("nothing-of-that-name", 1))
		note(nil, app.OnCallback("add", func(args []any) any { return args[0].(float64) + float64(len(args[1].(string))) }))
		note(app.Invoke("add", 2, "three"))
		note(app.Invoke("add", "two", 3)) // the wrong way round: an error, not a panic
		note(app.Invoke("add"))
		note(app.InvokeGlobal("Theme", "name"))
		note(nil, app.SetGlobal("Theme", "back", "#ff8800"))
		note(app.GetGlobal("Theme", "back"))
		return got
	}
	want, got := use(compiled), use(read)
	for i := range want {
		if !reflect.DeepEqual(want[i], got[i]) {
			t.Errorf("step %d: compiled gives %v, read gives %v", i, want[i], got[i])
		}
	}
	t.Logf("both give %v", want)
}

// TestLoadPrecompiledOutOfDate: bytes that don't fit are never shown. The app compiles
// what it has instead.
func TestLoadPrecompiledOutOfDate(t *testing.T) {
	lockSlint(t)
	good := precompile(t, precompileUI(t), fluent()...)
	mark := bytes.IndexByte(good, '\n') + 1
	head := mark + 4 + int(binary.LittleEndian.Uint32(good[mark:]))

	edit := func(name, from, to string) func(fstest.MapFS) {
		return func(fsys fstest.MapFS) {
			old := string(fsys[name].Data)
			if !strings.Contains(old, from) {
				t.Fatalf("%s has no %q", name, from)
			}
			fsys[name] = &fstest.MapFile{Data: []byte(strings.Replace(old, from, to, 1))}
		}
	}
	bytesWith := func(change func([]byte) []byte) []byte { return change(bytes.Clone(good)) }
	for _, tc := range []struct {
		what string
		edit func(fstest.MapFS)
		data []byte
		opts []slint.Option
		read bool
	}{
		{what: "nothing changed", read: true},
		{what: "the entry edited", edit: edit("app.slint", "count: 7", "count: 8")},
		{what: "an import of an import edited", edit: edit("parts/theme.slint", "light", "dark")},
		{what: "an image replaced", edit: func(f fstest.MapFS) { f["icons/dot.png"] = &fstest.MapFile{Data: pngBytes(t, 5, 5)} }},
		{what: "a file added that the markup doesn't name", edit: func(f fstest.MapFS) { f["other.slint"] = &fstest.MapFile{} }, read: true},
		{what: "another style", opts: []slint.Option{slint.WithStyle("material")}},
		{what: "another edition", opts: fluent(slint.WithEdition(1, 18))},
		{what: "no bytes", data: []byte{}},
		{what: "other bytes", data: []byte("export component App inherits Window {}")},
		{what: "only the mark", data: good[:mark]},
		{what: "cut off in the head", data: good[:head-10]},
		{what: "cut off in the unit", data: good[:len(good)-10]},
		{what: "a longer head than there is", data: bytesWith(func(b []byte) []byte {
			binary.LittleEndian.PutUint32(b[mark:], 1<<31)
			return b
		})},
		{what: "a damaged head", data: bytesWith(func(b []byte) []byte { b[mark+4] = 'x'; return b })},
		{what: "a damaged unit", data: bytesWith(func(b []byte) []byte { b[head+(len(b)-head)/2] ^= 1; return b })},
		{what: "written by another Slint", data: bytesWith(func(b []byte) []byte {
			return bytes.Replace(b, []byte(`{"format":"v`), []byte(`{"format":"w`), 1)
		})},
	} {
		t.Run(tc.what, func(t *testing.T) {
			fsys := precompileUI(t)
			if tc.edit != nil {
				tc.edit(fsys)
			}
			data, opts := good, fluent()
			if tc.data != nil {
				data = tc.data
				if len(data) > 0 && bytes.Equal(data, good) {
					t.Fatal("this case changes nothing")
				}
			}
			if tc.opts != nil {
				opts = tc.opts
			}
			c, err := slint.LoadPrecompiled(data, fsys, "app.slint", opts...)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if c.Precompiled() != tc.read {
				t.Errorf("Precompiled() = %v, want %v", c.Precompiled(), tc.read)
			}
		})
	}

	// An image that wasn't there when this was precompiled, and is now.
	fsys := precompileUI(t)
	delete(fsys, "icons/dot.png")
	data := precompile(t, fsys, fluent()...)
	for _, there := range []bool{false, true} {
		if there {
			fsys["icons/dot.png"] = precompileUI(t)["icons/dot.png"]
		}
		c, err := slint.LoadPrecompiled(data, fsys, "app.slint", fluent()...)
		if err != nil {
			t.Fatal(err)
		}
		if c.Precompiled() == there {
			t.Errorf("the image there: %v, Precompiled() = %v", there, c.Precompiled())
		}
		c.Close()
	}

	// Markup with errors is reported by the compiler, as without the bytes.
	fsys = precompileUI(t)
	edit("app.slint", "width: 320px", "width: 320")(fsys)
	if _, err := slint.LoadPrecompiled(good, fsys, "app.slint", fluent()...); err == nil {
		t.Error("no error for markup that has one")
	} else if _, ok := err.(*slint.DiagnosticError); !ok {
		t.Errorf("a %T for markup with an error, not a *DiagnosticError: %v", err, err)
	}
}

// TestPrecompileRefuses: what can't be kept as bytes says so when the app is built.
func TestPrecompileRefuses(t *testing.T) {
	needsPrecompile(t)
	dir := t.TempDir()
	home, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(home)
	if err := os.WriteFile(filepath.Join(dir, "stray.slint"), []byte(`export component Stray {}`), 0o644); err != nil {
		t.Fatal(err)
	}
	one := func(src string) fstest.MapFS { return fstest.MapFS{"app.slint": {Data: []byte(src)}} }
	fine := one(`export component App inherits Window {}`)
	loader := func(string) (string, bool) { return "", false }
	for _, tc := range []struct {
		what string
		fsys fstest.MapFS
		opts []slint.Option
		want string
	}{
		{"no style", fine, nil, "native style"},
		{"the native style", fine, []slint.Option{slint.WithStyle("native")}, "native style"},
		{"include paths", fine, fluent(slint.WithIncludePaths(dir)), "include paths"},
		{"library paths", fine, fluent(slint.WithLibraryPaths(map[string]string{"x": dir})), "library paths"},
		{"a file loader", fine, fluent(slint.WithFileLoader(loader)), "a file loader"},
		{"no such file", fstest.MapFS{}, fluent(), "app.slint"},
		{"an error in the markup", one(`export component App inherits Window { width: 320; }`), fluent(), "app.slint:1"},
		{"markup that only the disk has", one(`import { Stray } from "stray.slint"; export component App inherits Window { Stray {} }`), fluent(), "stray.slint"},
	} {
		t.Run(tc.what, func(t *testing.T) {
			data, err := slint.Precompile(tc.fsys, "app.slint", tc.opts...)
			if err == nil {
				t.Fatalf("no error, and %d bytes", len(data))
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q doesn't say %q", err, tc.want)
			}
		})
	}
}
