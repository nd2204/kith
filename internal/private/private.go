// Package private keeps files holding secrets to the user who runs kith
// (PRD 20): mode 0700 for directories and 0600 for files on Unix, an ACL
// with a single entry for the user on Windows.
package private

// Dir makes dir and its missing parents, then keeps dir to the user. On
// Unix an existing dir must be a real directory the user owns: in a shared
// /tmp someone else could have made it first.
func Dir(dir string) error { return dirOnly(dir) }

// File keeps the existing file at path to the user.
func File(path string) error { return fileOnly(path) }

// Check reports, as an error, how path is open to anyone but the user.
func Check(path string) error { return check(path) }
