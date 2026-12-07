package scard

import "sync"

type pool[T any] struct{ p sync.Pool }

func newPool[T any](newT func() *T) *pool[T] {
	return &pool[T]{p: sync.Pool{New: func() any { return newT() }}}
}

func (p *pool[T]) get() *T {
	v, _ := p.p.Get().(*T)
	return v
}

func (p *pool[T]) put(v *T) { p.p.Put(v) }

// recvBuffers back the response of Transmit and Control, which can be 64 KB.
var recvBuffers = newPool(func() *[maxRecvLength]byte { return new([maxRecvLength]byte) })
