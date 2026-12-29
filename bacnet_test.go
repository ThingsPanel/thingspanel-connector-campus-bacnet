// SPDX-License-Identifier: MIT
package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	sdk "github.com/thingspanel/device-connector-sdk-go"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Independent synthetic responder. Literal BVLL/NPDU/APDU fields and object checks;
// it does not use the production encoder/decoder to produce replies.
func simulator(t *testing.T, instance uint32, value byte, fail bool) string {
	t.Helper()
	c, e := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { c.Close() })
	go func() {
		b := make([]byte, 1024)
		for {
			n, src, e := c.ReadFromUDP(b)
			if e != nil {
				return
			}
			q := append([]byte{}, b[:n]...)
			var a []byte
			if n == 8 && q[6] == 0x10 && q[7] == 8 {
				obj := make([]byte, 4)
				binary.BigEndian.PutUint32(obj, 8<<22|instance)
				a = append([]byte{0x10, 0, 0xc4}, obj...)
				a = append(a, 0x22, 0x05, 0xc4, 0x91, 3, 0x21, 1)
			} else if n == 17 && q[9] == 12 {
				obj := binary.BigEndian.Uint32(q[11:15])
				prop := q[16]
				if prop == 75 && obj == 8<<22|instance {
					a = append([]byte{0x30, q[8], 12, 0x0c}, q[11:15]...)
					a = append(a, 0x19, 75, 0x3e, 0xc4)
					a = append(a, q[11:15]...)
					a = append(a, 0x3f)
				} else if prop == 85 && obj == 0 && !fail {
					a = append([]byte{0x30, q[8], 12, 0x0c}, q[11:15]...)
					a = append(a, 0x19, 85, 0x3e, 0x21, value, 0x3f)
				} else {
					a = []byte{0x50, q[8], 12, 0x91, 1, 0x91, 31}
				}
			} else {
				continue
			}
			out := append([]byte{0x81, 10, 0, 0, 1, 0}, a...)
			binary.BigEndian.PutUint16(out[2:4], uint16(len(out)))
			c.WriteToUDP(out, src)
		}
	}()
	return c.LocalAddr().String()
}
func TestTwoDevicesAndErrors(t *testing.T) {
	a := simulator(t, 2001, 17, false)
	b := simulator(t, 2002, 29, false)
	for _, x := range []struct {
		addr string
		id   uint32
		v    uint32
	}{{a, 2001, 17}, {b, 2002, 29}} {
		v, e := Poll(context.Background(), "", Device{x.addr, x.id, []Point{{"value", 0, 0}}})
		if e != nil || v["value"] != x.v {
			t.Fatalf("%v %v", v, e)
		}
	}
	if _, e := Poll(context.Background(), "", Device{a, 2002, []Point{{"value", 0, 0}}}); e == nil {
		t.Fatal("wrong identity accepted")
	}
	bad := simulator(t, 2003, 0, true)
	if _, e := Poll(context.Background(), "", Device{bad, 2003, []Point{{"value", 0, 0}}}); e == nil {
		t.Fatal("error ack accepted")
	}
}
func TestDiscoveryNoFixedDevices(t *testing.T) {
	a := simulator(t, 2001, 17, false)
	b := simulator(t, 2002, 29, false)
	ds, e := Discover(context.Background(), Config{Targets: []string{a, b}})
	if e != nil || len(ds) != 2 || ds[0].Instance != 2001 || ds[1].Instance != 2002 {
		t.Fatalf("%v %v", ds, e)
	}
	c, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	defer c.Close()
	ds, e = Discover(context.Background(), Config{Targets: []string{c.LocalAddr().String()}})
	if e != nil || len(ds) != 0 {
		t.Fatalf("phantom device: %v %v", ds, e)
	}
	dup := simulator(t, 2001, 1, false)
	if _, e = Discover(context.Background(), Config{Targets: []string{a, dup}}); e == nil {
		t.Fatal("duplicate instance accepted")
	}
}
func TestMalformedAndCancellation(t *testing.T) {
	for _, b := range [][]byte{nil, {0x81, 10, 0, 9, 1, 0, 0, 0}, {0x81, 4, 0, 8, 1, 0, 0, 0}} {
		if _, e := unpack(b); e == nil {
			t.Fatal("malformed accepted")
		}
	}
	for _, b := range [][]byte{{0x44, 0x7f, 0x80, 0, 0}, {0x45}, {0x21}} {
		if _, e := scalar(b); e == nil {
			t.Fatal("bad scalar accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	_, e := Poll(ctx, "", Device{simulator(t, 2001, 0, false), 2001, []Point{{"v", 0, 0}}})
	if e == nil || time.Since(start) > time.Second {
		t.Fatal("cancellation failed")
	}
}
func TestBindingToMQTTAndUnbind(t *testing.T) {
	addr := simulator(t, 2001, 42, false)
	bound := true
	calls := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("missing runtime identity")
		}
		calls++
		rows := []any{}
		if bound {
			rows = append(rows, map[string]any{"voucher": map[string]any{"scope": "lab"}, "devices": []any{map[string]any{"id": "uuid-1", "protocol_config": Device{addr, 2001, []Point{{"reading", 0, 0}}}, "voucher": map[string]any{"username": "bound-user", "password": "bound-password"}}}})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": rows})
	}))
	defer api.Close()
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer ln.Close()
	received := make(chan string, 1)
	go func() {
		c, e := ln.Accept()
		if e != nil {
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(time.Second))
		read := func() []byte {
			h := make([]byte, 2)
			if _, e := io.ReadFull(c, h); e != nil {
				return nil
			}
			n := int(h[1] & 127)
			if h[1]&128 != 0 {
				x := make([]byte, 1)
				io.ReadFull(c, x)
				n += int(x[0]) * 128
			}
			b := make([]byte, n)
			io.ReadFull(c, b)
			return b
		}
		read()
		c.Write([]byte{0x20, 2, 0, 0})
		b := read()
		if len(b) > 21 {
			received <- string(b[21:])
		}
		c.Write([]byte{0x40, 2, 0, 1})
	}()
	h := &connector{platform: sdk.NewPlatformClient(sdk.ConnectorInfo{BackendURL: api.URL, RuntimeToken: "test-token"}, nil), broker: "tcp://" + ln.Addr().String()}
	if e = h.cycle(context.Background()); e != nil {
		t.Fatal(e)
	}
	select {
	case p := <-received:
		if p != "{\"reading\":42}" {
			t.Fatal(p)
		}
	case <-time.After(time.Second):
		t.Fatal("no MQTT payload")
	}
	if calls != 2 {
		t.Fatal("binding not rechecked")
	}
	bound = false
	if e = h.cycle(context.Background()); e != nil {
		t.Fatal(e)
	}
	bs, e := h.bindings(context.Background())
	if e != nil || len(bs) != 0 {
		t.Fatal("unbind not applied")
	}
}

func TestReadPropertyContextTag(t *testing.T) {
	b := uintTag(1, 85)
	if len(b) != 2 || b[0] != 0x19 || b[1] != 0x55 {
		t.Fatalf("property identifier context encoding: %x", b)
	}
}

func TestConfirmedRequestExpectsReply(t *testing.T) {
	b := frame([]byte{0, 5, 1, 12}, false)
	if b[5] != 4 {
		t.Fatalf("confirmed NPDU missing expecting-reply: %x", b)
	}
	if frame([]byte{0x10, 8}, false)[5] != 0 {
		t.Fatal("Who-Is should not expect confirmed reply")
	}
}
