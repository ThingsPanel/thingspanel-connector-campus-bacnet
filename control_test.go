// SPDX-License-Identifier: MIT
package main

import (
	"math"
	"testing"
)

func TestWriteTypesAndBounds(t *testing.T) {
	r := WriteRule{Type: "real", Min: 10, Max: 30}
	b, e := encodeWrite(r, float64(24), false)
	if e != nil || len(b) != 5 || b[0] != 0x44 {
		t.Fatal(b, e)
	}
	for _, v := range []any{float64(99), math.NaN(), "24", true} {
		if _, e = encodeWrite(r, v, false); e == nil {
			t.Fatal("invalid value accepted")
		}
	}
	b, e = encodeWrite(r, nil, true)
	if e != nil || len(b) != 1 || b[0] != 0 {
		t.Fatal("release must encode application NULL")
	}
	for _, typ := range []string{"unsigned", "signed", "enumerated"} {
		r.Type = typ
		if _, e = encodeWrite(r, 24.5, false); e == nil {
			t.Fatal("fractional integer accepted")
		}
	}
	r.Type = "boolean"
	if _, e = encodeWrite(r, 1.0, false); e == nil {
		t.Fatal("numeric boolean accepted")
	}
}
