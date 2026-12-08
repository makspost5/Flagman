//go:build !unix

package main

// restrictUmask is a no-op where there is no umask (Windows: the data directory's ACL applies).
func restrictUmask() {}
