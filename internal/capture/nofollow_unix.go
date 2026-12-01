//go:build unix

package capture

import "syscall"

// noFollow makes opening a transcript fail if it is a symlink.
const noFollow = syscall.O_NOFOLLOW
