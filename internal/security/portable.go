//go:build !linux

// Package security holds the greeting program's Linux permissions.
package security

// Apply leaves other platforms unchanged.
func Apply() {}
