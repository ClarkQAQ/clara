// Package gobash provides a sandboxed bash environment with a virtual
// filesystem.
//
// The library uses mvdan.cc/sh/v3 to interpret scripts and provides a
// just-bash-inspired registry of built-in commands. Shell filesystem
// handlers use the configured filesystem, which is in memory by default.
// Network access requires explicit configuration.
//
// # Concurrency
//
// A *Bash is safe for concurrent Exec calls; calls serialize on an
// internal mutex.
package gobash
