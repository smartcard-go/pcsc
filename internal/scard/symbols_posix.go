//go:build (darwin || linux) && (amd64 || arm64) && !cgobindings

package scard

var unsuffixed = symbols{"SCardListReaders", "SCardConnect", "SCardGetStatusChange", "SCardStatus", "SCardControl", "SCardListReaderGroups"}
