//go:build !unix

package capture

// noFollow is unavailable here; Collect already skips entries that are not
// regular files, and readSession checks the opened file is regular.
const noFollow = 0
