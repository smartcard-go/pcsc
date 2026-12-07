//go:build !((darwin || linux || windows) && (amd64 || arm64))

package scard

// Load reports ErrUnsupported: the module binds macOS, Linux and Windows on
// amd64 and arm64, and builds everywhere else so that dependents compile. It is
// a variable, as it is where the library loads, so a test can replace it.
var Load = func() (Backend, error) { return nil, ErrUnsupported }
