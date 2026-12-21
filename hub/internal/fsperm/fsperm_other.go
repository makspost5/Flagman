//go:build !windows

package fsperm

func private(string, bool) error { return nil }
