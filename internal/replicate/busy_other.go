//go:build !windows

package replicate

// busy reports whether err means another process holds the file for a
// moment; only Windows locks files that way.
func busy(error) bool { return false }
