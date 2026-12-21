// Package fsperm keeps the hub's secrets readable only by the user the hub runs as.
//
// On Unix the modes the hub creates files with (0700 directories, 0600 files) already do that.
// On Windows a file's mode means nothing: a new file takes the ACL of its folder, and a folder
// in the user's profile can carry entries for other accounts (a sandbox account of another
// tool, a second user, a profile moved to a drive where Authenticated Users may read). There
// the hub replaces the ACL with its own, not inherited from the parent: full control for the
// current user, SYSTEM and the Administrators group, nobody else.
package fsperm

// PrivateDir limits path, a directory, and what is in it to the current user (see the package
// comment). Files made in it later get the same ACL. A no-op outside Windows.
func PrivateDir(path string) error { return private(path, true) }

// PrivateFile limits path, a file, to the current user. A no-op outside Windows.
func PrivateFile(path string) error { return private(path, false) }
