package surge

import "errors"

// ErrNotImplemented is returned by M1 compiler entrypoints until implemented.
var ErrNotImplemented = errors.New("surge compiler not yet implemented (scheduled for M1)")

// Compile parses, substitutes arguments, merges, validates, and serializes a
// subscription's ordered module inputs deterministically.
func Compile(_ CompileRequest) (CompileResult, error) {
	return CompileResult{}, ErrNotImplemented
}
