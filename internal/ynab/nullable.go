package ynab

import (
	"bytes"
	"encoding/json"
)

// Nullable is a request field that may be left out, sent as null, or sent
// with a value. The API takes null to clear a field, such as the category of
// a transaction or the goal of a category, and leaves a field that is left
// out as it is. Fields of this type carry the omitzero tag: the zero value
// is left out.
type Nullable[T any] struct {
	value T
	set   bool
	null  bool
}

// Value returns a field sent with v.
func Value[T any](v T) Nullable[T] { return Nullable[T]{value: v, set: true} }

// Null returns a field sent as null.
func Null[T any]() Nullable[T] { return Nullable[T]{set: true, null: true} }

// FromPtr returns a field sent with *p, or as null when p is nil.
func FromPtr[T any](p *T) Nullable[T] {
	if p == nil {
		return Null[T]()
	}
	return Value(*p)
}

// IsZero reports whether the field is left out.
func (n Nullable[T]) IsZero() bool { return !n.set }

// IsNull reports whether the field is sent as null.
func (n Nullable[T]) IsNull() bool { return n.set && n.null }

// Get returns the value and whether the field is sent with one.
func (n Nullable[T]) Get() (T, bool) { return n.value, n.set && !n.null }

// MarshalJSON writes the value, or null.
func (n Nullable[T]) MarshalJSON() ([]byte, error) {
	if !n.set || n.null {
		return []byte("null"), nil
	}
	return json.Marshal(n.value)
}

// UnmarshalJSON reads a value or null; either marks the field as given.
func (n *Nullable[T]) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		*n = Null[T]()
		return nil
	}
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*n = Value(v)
	return nil
}
