package pane

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"time"
)

// leaseFresh is how long a pane counts as open after its last sign of life. One
// look can take a while when a colleague's Doot is slow to answer.
const leaseFresh = 90 * time.Second

// Lease marks which pane does the checking and alerting, and lets an agent
// session see whether any pane is open.
type Lease struct {
	path string
	id   string
}

// NewLease returns this program's lease in the Doot folder.
func NewLease(dir string) *Lease {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return &Lease{path: filepath.Join(dir, "pane"), id: hex.EncodeToString(b[:])}
}

// Open reports whether a pane is running.
func (l *Lease) Open() bool {
	fi, err := os.Stat(l.path)
	return err == nil && time.Since(fi.ModTime()) < leaseFresh
}

// Hold takes or renews the lease. It is false while another pane has it.
func (l *Lease) Hold() bool {
	if l.Open() {
		if owner, err := os.ReadFile(l.path); err == nil && string(owner) != l.id {
			return false
		}
	}
	return os.WriteFile(l.path, []byte(l.id), 0o600) == nil
}

// Release gives the lease up if this program has it.
func (l *Lease) Release() {
	if owner, err := os.ReadFile(l.path); err == nil && string(owner) == l.id {
		_ = os.Remove(l.path)
	}
}
