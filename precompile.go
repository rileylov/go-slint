package slint

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io/fs"
	"maps"
	pathpkg "path"
	"slices"
	"strings"

	"github.com/rileylov/go-slint/slintsys"
)

// Precompile compiles like [CompileFS], and gives back what came of it as bytes, for
// [LoadPrecompiled] to read. Compiling is most of what an app with a big interface does
// before its window opens; reading takes a small part of that time, and less memory.
//
// `goslint generate -precompile` does all of this for a generated binding. By hand, run
// Precompile when the app is built, and embed the bytes beside the markup.
//
// All of the markup has to be in fsys, so it doesn't go with [WithIncludePaths],
// [WithLibraryPaths] or [WithFileLoader]. Nor does the "native" style (also the default
// without [WithStyle]), which stands for another one on each system.
func Precompile(fsys fs.FS, entry string, opts ...Option) ([]byte, error) {
	format := slintsys.PrecompiledFormat()
	if format == "" {
		return nil, errors.New("slint: precompile: this libgoslint was built without precompiled markup")
	}
	settings, err := settingsOf(opts)
	if err != nil {
		return nil, fmt.Errorf("slint: precompile: %w", err)
	}
	read := &recordingFS{fsys: fsys, found: map[string][]byte{}, missing: map[string]bool{}}
	src, imports, err := fromFS(read, entry)
	if err != nil {
		return nil, err
	}
	c := slintsys.NewCompiler()
	defer c.Free()
	imports(c)
	for _, o := range opts {
		o(c)
	}
	unit, err := c.Precompile(src, entry)
	if err != nil {
		return nil, fmt.Errorf("slint: %w", err)
	}
	// It compiled without them, so the compiler found them itself: on this computer.
	if len(read.outside) > 0 {
		return nil, fmt.Errorf("slint: precompile: imported from the disk, not from the fs.FS: %s", strings.Join(read.outside, ", "))
	}
	head := precompiledHead{
		Format:   format,
		Settings: settings,
		Entry:    entry,
		Files:    slices.Sorted(maps.Keys(read.found)),
		Missing:  slices.Sorted(maps.Keys(read.missing)),
		Unit:     crc32.ChecksumIEEE(unit),
	}
	if head.Sum, err = head.sum(read); err != nil {
		return nil, fmt.Errorf("slint: precompile: %w", err)
	}
	text, err := json.Marshal(head)
	if err != nil {
		return nil, fmt.Errorf("slint: precompile: %w", err)
	}
	out := binary.LittleEndian.AppendUint32([]byte(precompiledMark), uint32(len(text)))
	return append(append(out, text...), unit...), nil
}

// LoadPrecompiled is [CompileFS] for an app that has the bytes of [Precompile] as well:
// it reads those instead of compiling.
//
// It does so only if they still fit: the same markup and images in fsys, the same
// options, and the Slint release that wrote them. Otherwise (the markup has been edited
// since, or go-slint updated) it compiles as usual, so bytes that are out of date cost
// time and are never shown. [Compilation.Precompiled] tells which it was.
func LoadPrecompiled(data []byte, fsys fs.FS, entry string, opts ...Option) (*Compilation, error) {
	if unit := fittingUnit(data, fsys, entry, opts); unit != nil {
		if r, err := slintsys.ResultFromPrecompiled(unit); err == nil {
			return &Compilation{result: r, precompiled: true}, nil
		}
	}
	return CompileFS(fsys, entry, opts...)
}

// Precompiled reports whether this was read by [LoadPrecompiled], not compiled.
func (c *Compilation) Precompiled() bool { return c.precompiled }

// precompiledMark is how the bytes begin. (The NUL has git take them for what they are,
// not for text whose line endings it may change.)
const precompiledMark = "goslint precompiled markup\x00\n"

// precompiledHead comes next, as JSON after its length: what the compiled unit was made
// from, and by what. The unit is all the rest.
type precompiledHead struct {
	Format   string   `json:"format"`   // slintsys.PrecompiledFormat
	Settings string   `json:"settings"` // the style and the edition
	Entry    string   `json:"entry"`
	Files    []string `json:"files"`             // the markup and the images that were read…
	Missing  []string `json:"missing,omitempty"` // …and those that weren't there
	Sum      []byte   `json:"sum"`               // a SHA-256 of what was in them
	Unit     uint32   `json:"unit"`              // a CRC-32 of the compiled unit
}

// sum is Sum for the files as they are in fsys.
func (h *precompiledHead) sum(fsys fs.FS) ([]byte, error) {
	s := sha256.New()
	for _, name := range h.Files {
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(s, "%d %s %d\n", len(name), name, len(b))
		s.Write(b)
	}
	return s.Sum(nil), nil
}

// fittingUnit is the compiled unit in data; nil if that isn't what compiling entry from
// fsys with these options would come to.
func fittingUnit(data []byte, fsys fs.FS, entry string, opts []Option) []byte {
	rest, ok := bytes.CutPrefix(data, []byte(precompiledMark))
	if !ok || len(rest) < 4 {
		return nil
	}
	n := binary.LittleEndian.Uint32(rest)
	if rest = rest[4:]; uint64(n) > uint64(len(rest)) {
		return nil
	}
	text, unit := rest[:n], rest[n:]
	var head precompiledHead
	if json.Unmarshal(text, &head) != nil || head.Entry != entry ||
		head.Format == "" || head.Format != slintsys.PrecompiledFormat() {
		return nil
	}
	if settings, err := settingsOf(opts); err != nil || settings != head.Settings {
		return nil
	}
	for _, name := range head.Missing {
		if _, err := fs.Stat(fsys, name); err == nil {
			return nil // it is there now
		}
	}
	if sum, err := head.sum(fsys); err != nil || !bytes.Equal(sum, head.Sum) {
		return nil
	}
	if crc32.ChecksumIEEE(unit) != head.Unit {
		return nil
	}
	return unit
}

// settingsOf is what opts come to, for telling whether two compiles of the same markup
// come to the same thing. An error if they bring in more than what is in the fs.FS.
func settingsOf(opts []Option) (string, error) {
	c := slintsys.NewCompiler()
	defer c.Free()
	for _, o := range opts {
		o(c)
	}
	return c.Settings()
}

// recordingFS remembers what was read from fsys, and what wasn't there. outside has the
// markup among that.
type recordingFS struct {
	fsys    fs.FS
	found   map[string][]byte
	missing map[string]bool
	outside []string
}

func (r *recordingFS) Open(name string) (fs.File, error) { return r.fsys.Open(name) }

func (r *recordingFS) ReadFile(name string) ([]byte, error) {
	if b, ok := r.found[name]; ok {
		return b, nil
	}
	b, err := fs.ReadFile(r.fsys, name)
	if err == nil {
		r.found[name] = b
		return b, nil
	}
	if fs.ValidPath(name) {
		r.missing[name] = true
	}
	if pathpkg.Ext(name) == ".slint" {
		r.outside = append(r.outside, name)
	}
	return nil, err
}
