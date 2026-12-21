// Package field holds a body field that is absent, null or set.
package field

import (
	"bytes"
	"encoding/json"
)

type Field[T any] struct {
	Present bool
	Value   *T
}

// UnmarshalJSON reads a set value strictly, so a key outside a contact's schema is refused as it is at the top level.
func (f *Field[T]) UnmarshalJSON(b []byte) error {
	f.Present = true
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		f.Value = nil
		return nil
	}
	f.Value = new(T)
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	return dec.Decode(f.Value)
}
