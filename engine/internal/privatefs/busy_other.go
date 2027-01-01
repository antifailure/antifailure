//go:build !windows

package privatefs

// busy is a matter of Windows. Elsewhere an open file can be replaced.
func busy(error) bool { return false }
