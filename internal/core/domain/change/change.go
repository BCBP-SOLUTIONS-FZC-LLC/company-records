// Package change holds what an audit entry says about a change (LLD §2.6 item 2): the fields that changed, and the
// SHA-256 of the new value of each clear one.
package change

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"time"
)

type Change struct {
	Fields []string
	Hashes map[string]string
}

func New() Change { return Change{Hashes: map[string]string{}} }

// Note records a clear field that changed, with the hash of its new value. An encrypted field is added to Fields by
// name and never hashed (Appendix A S1-11).
func (c *Change) Note(name string, value any, changed bool) {
	if changed {
		c.Fields = append(c.Fields, name)
		c.Hashes[name] = Hash(value)
	}
}

// EqualText compares two optional texts: both absent, or both set to the same value.
func EqualText(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// EqualTime compares two optional instants.
func EqualTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

func Hash(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// VersionMetadata is Metadata for a library version, which is named by its number.
func (c Change) VersionMetadata(versionNo int64) map[string]any {
	return map[string]any{"version_no": versionNo, "fields": slices.Clone(c.Fields), "hashes": c.Hashes}
}

// Metadata is the audit entry's own content besides its target and actor.
func (c Change) Metadata(version int64) map[string]any {
	return map[string]any{"record_version": version, "fields": slices.Clone(c.Fields), "hashes": c.Hashes}
}
