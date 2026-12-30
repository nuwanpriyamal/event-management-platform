// Package httpx holds HTTP plumbing shared by handlers: tri-state optional
// fields for PATCH, problem responses, and JSON helpers.
package httpx

import (
	"bytes"
	"encoding/json"
)

// Optional distinguishes the three states a JSON Merge Patch field can be in:
//
//	absent         -> Set == false             (leave the stored value alone)
//	"field": null  -> Set == true, Null == true (clear it)
//	"field": value -> Set == true, Value holds it
//
// A plain pointer cannot tell the first two apart, which is the bug this type
// exists to prevent. Absence works because encoding/json only calls
// UnmarshalJSON for keys that are present in the document.
type Optional[T any] struct {
	Set   bool
	Null  bool
	Value T
}

// UnmarshalJSON implements json.Unmarshaler.
func (o *Optional[T]) UnmarshalJSON(b []byte) error {
	o.Set = true
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		o.Null = true
		var zero T
		o.Value = zero
		return nil
	}
	o.Null = false
	return json.Unmarshal(b, &o.Value)
}

// MarshalJSON writes null for unset or null values (used only in tests and logs).
func (o Optional[T]) MarshalJSON() ([]byte, error) {
	if !o.Set || o.Null {
		return []byte("null"), nil
	}
	return json.Marshal(o.Value)
}

// Present reports whether the field was provided with a non-null value.
func (o Optional[T]) Present() bool { return o.Set && !o.Null }

// Of returns a set, non-null Optional.
func Of[T any](v T) Optional[T] { return Optional[T]{Set: true, Value: v} }

// Null returns a set, null Optional.
func Null[T any]() Optional[T] { return Optional[T]{Set: true, Null: true} }
