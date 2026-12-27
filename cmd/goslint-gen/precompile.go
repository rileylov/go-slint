package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	slint "github.com/rileylov/go-slint"
	"github.com/rileylov/go-slint/slintsys"
)

// precompiledName is the file that goes beside the generated out: app.slintc for
// app.slint.go.
func precompiledName(out string) string {
	return strings.TrimSuffix(strings.TrimSuffix(filepath.Base(out), ".go"), ".slint") + ".slintc"
}

// precompileMarkup compiles entry (an absolute path) as the generated code will: with the
// same options, and from no other files than the ones it embeds. With a library that
// can't, it comes to nothing at all, and the app compiles its markup as it starts.
func precompileMarkup(entry string, opts compileOpts, embeds []string) ([]byte, error) {
	if slintsys.PrecompiledFormat() == "" {
		fmt.Fprintln(os.Stderr, "goslint: warning: -precompile: this libgoslint was built without it, so the app will compile its markup when it starts")
		return nil, nil
	}
	dir, name := filepath.Split(entry)
	// The compiler also looks in the working directory, and notes the absolute path of
	// what it finds there. In an empty one there is nothing to find, so the result is
	// the same on every computer.
	home, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	empty, err := os.MkdirTemp("", "goslint-precompile")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(empty)
	if err := os.Chdir(empty); err != nil {
		return nil, err
	}
	defer os.Chdir(home)
	options := []slint.Option{slint.WithStyle(opts.style)}
	if opts.edition != nil {
		options = append(options, slint.WithEdition(uint(opts.edition.major), uint(opts.edition.minor)))
	}
	return slint.Precompile(embedded{os.DirFS(dir), append(embeds, name)}, name, options...)
}

// embedded is a directory as the generated package sees it: only what it embeds is there.
type embedded struct {
	fs.FS
	names []string
}

func (e embedded) Open(name string) (fs.File, error) {
	if !slices.Contains(e.names, name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return e.FS.Open(name)
}
