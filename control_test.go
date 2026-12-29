// SPDX-License-Identifier: MIT
package main

import (
	"encoding/json"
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

func TestPlatformSuccessACKExact(t *testing.T) {
	raw, e := json.Marshal(controlResult{Result: "success", Message: "must not leak", Values: map[string]any{"setpoint": 24}})
	if e != nil || string(raw) != `{"result":0}` {
		t.Fatalf("unexpected success ACK: %s %v", raw, e)
	}
	raw, e = json.Marshal(controlResult{Result: "failed", Message: "readback failed", Values: map[string]any{"setpoint": 20}})
	var v map[string]any
	if e != nil || json.Unmarshal(raw, &v) != nil || v["result"] != float64(1) || v["errcode"] != "not_confirmed" || v["values"] != nil {
		t.Fatalf("failure compatibility: %s", raw)
	}
}

// Match the owning backend's envelope field type: an object in values breaks ACK decoding.
func TestACKCompatibleWithBackendByteEnvelope(t *testing.T) {
	type envelope struct {
		Values []byte `json:"values"`
	}
	for _, r := range []controlResult{{Result: "success", Values: map[string]any{"setpoint": 24}}, {Result: "failed", Message: "not confirmed", Values: map[string]any{"setpoint": 20}}} {
		raw, e := json.Marshal(r)
		if e != nil {
			t.Fatal(e)
		}
		var wire envelope
		if e = json.Unmarshal(raw, &wire); e != nil {
			t.Fatalf("backend envelope rejects ACK %s: %v", raw, e)
		}
		if len(wire.Values) != 0 {
			t.Fatal("ACK must omit values")
		}
	}
	var old envelope
	if json.Unmarshal([]byte(`{"result":0,"values":{"setpoint":24}}`), &old) == nil {
		t.Fatal("regression fixture must reproduce the old envelope type error")
	}
}
