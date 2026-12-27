package slintsys

/*
#include <stdlib.h>
#include "goslint.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"unsafe"
)

// PrecompiledFormat says what Precompile's bytes can be read by: only a library with
// the same format. It changes with every Slint release. "" if this library was built
// without precompiled markup.
func PrecompiledFormat() string { return takeString(C.goslint_precompiled_format()) }

// Precompile compiles `.slint` source to bytes that ResultFromPrecompiled reads. Unlike
// with BuildFromSource, markup that has errors is an error here.
func (c *Compiler) Precompile(src, path string) ([]byte, error) {
	cs := C.CString(src)
	defer C.free(unsafe.Pointer(cs))
	cp := C.CString(path)
	defer C.free(unsafe.Pointer(cp))
	var n C.size_t
	p := C.goslint_compiler_precompile(c.ptr, cs, cp, &n)
	if p == nil {
		return nil, errors.New(lastErrorOr("precompile"))
	}
	defer C.goslint_bytes_free(p, n)
	return append([]byte(nil), unsafe.Slice((*byte)(unsafe.Pointer(p)), int(n))...), nil
}

// ResultFromPrecompiled reads what Precompile gave back. The Result has no diagnostics.
func ResultFromPrecompiled(data []byte) (*Result, error) {
	if len(data) == 0 {
		return nil, errors.New("read precompiled: no data")
	}
	// (No Go pointers in data, and the library copies what it keeps.)
	p := C.goslint_result_from_precompiled((*C.uint8_t)(unsafe.Pointer(&data[0])), C.size_t(len(data)))
	return newResult(p, "read precompiled")
}

// Settings puts the settings that change what a compile comes to into a string: two
// compilers with the same one compile the same markup to the same thing. An error if
// markup can come from elsewhere (include or library paths, a file loader), because then
// they needn't.
func (c *Compiler) Settings() (string, error) {
	if c.elsewhere != "" {
		return "", fmt.Errorf("%s: all of the markup has to be in the fs.FS", c.elsewhere)
	}
	return fmt.Sprintf("style=%s edition=%s", c.style, c.edition), nil
}
