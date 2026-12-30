//go:build (darwin || linux || windows) && (amd64 || arm64) && cgobindings

package scard

import "sync"

// Load loads the platform's PC/SC library once and returns its Backend.
var Load = sync.OnceValues(load)
