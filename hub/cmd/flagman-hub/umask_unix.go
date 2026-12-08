//go:build unix

package main

import "syscall"

// restrictUmask makes every file the hub creates readable by its own user only.
func restrictUmask() { syscall.Umask(0o077) }
