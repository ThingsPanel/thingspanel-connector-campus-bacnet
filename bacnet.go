// SPDX-License-Identifier: MIT
package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"sort"
	"time"
)

type Point struct {
	Name     string `json:"name"`
	Type     uint16 `json:"object_type"`
	Instance uint32 `json:"object_instance"`
}
type Device struct {
	Address  string  `json:"address"`
	Instance uint32  `json:"instance"`
	Points   []Point `json:"points,omitempty"`
}
type Config struct {
	Local        string               `json:"local"`
	Targets      []string             `json:"targets"`
	Broadcast    string               `json:"broadcast"`
	Scope        string               `json:"scope"`
	WriteEnabled bool                 `json:"write_enabled"`
	Rules        map[string]WriteRule `json:"write_rules"`
	Device
}

func (d Device) validate() error {
	a, e := net.ResolveUDPAddr("udp4", d.Address)
	if e != nil || a.IP.To4() == nil || a.Port < 1 || a.Port > 65535 || d.Instance >= 4194303 {
		return errors.New("invalid IPv4 address:port or device instance")
	}
	names := map[string]bool{}
	for _, p := range d.Points {
		if p.Name == "" || names[p.Name] || p.Type > 1023 || p.Instance > 4194303 {
			return errors.New("invalid or duplicate point")
		}
		names[p.Name] = true
	}
	return nil
}
func oid(t uint16, i uint32) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, uint32(t)<<22|i)
	return b
}
func uintTag(tag byte, v uint32) []byte {
	n := 1
	for x := v; x > 255; x >>= 8 {
		n++
	}
	b := []byte{tag<<4 | 8 | byte(n)}
	for i := n - 1; i >= 0; i-- {
		b = append(b, byte(v>>uint(i*8)))
	}
	return b
}
func frame(apdu []byte, broadcast bool) []byte {
	f := byte(10)
	if broadcast {
		f = 11
	}
	b := []byte{0x81, f, 0, 0, 1, 0}
	if len(apdu) > 0 && apdu[0]>>4 == 0 {
		b[5] = 4
	}
	b = append(b, apdu...)
	binary.BigEndian.PutUint16(b[2:4], uint16(len(b)))
	return b
}

// Only original unicast/broadcast BVLL and local NPDUs are supported.
func unpack(b []byte) ([]byte, error) {
	if len(b) < 8 || b[0] != 0x81 || (b[1] != 10 && b[1] != 11) || int(binary.BigEndian.Uint16(b[2:4])) != len(b) || b[4] != 1 || b[5]&0xa8 != 0 {
		return nil, errors.New("unsupported or malformed BACnet/IP packet")
	}
	return b[6:], nil
}
func open(ctx context.Context, local string) (*net.UDPConn, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if local == "" {
		local = "0.0.0.0:0"
	}
	a, e := net.ResolveUDPAddr("udp4", local)
	if e != nil {
		return nil, nil, e
	}
	c, e := net.ListenUDP("udp4", a)
	if e != nil {
		return nil, nil, e
	}
	deadline := time.Now().Add(2 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	c.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { c.Close() })
	return c, func() { stop(); c.Close() }, nil
}
func Discover(ctx context.Context, cfg Config) ([]Device, error) {
	c, close, e := open(ctx, cfg.Local)
	if e != nil {
		return nil, e
	}
	defer close()
	targets := append([]string{}, cfg.Targets...)
	if cfg.Broadcast != "" {
		targets = append(targets, cfg.Broadcast)
	}
	if len(targets) == 0 {
		return nil, errors.New("explicit targets or subnet broadcast required")
	}
	for _, t := range targets {
		a, e := net.ResolveUDPAddr("udp4", t)
		if e != nil || a.IP.To4() == nil || a.Port < 1 {
			return nil, errors.New("invalid discovery target")
		}
		_, e = c.WriteToUDP(frame([]byte{0x10, 8}, t == cfg.Broadcast), a)
		if e != nil {
			return nil, e
		}
	}
	found := map[uint32]Device{}
	buf := make([]byte, 2048)
	for {
		n, src, e := c.ReadFromUDP(buf)
		if e != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if ne, ok := e.(net.Error); ok && ne.Timeout() {
				break
			}
			return nil, e
		}
		a, e := unpack(buf[:n])
		if e != nil || len(a) < 12 || a[0] != 0x10 || a[1] != 0 || a[2] != 0xc4 {
			continue
		}
		v := binary.BigEndian.Uint32(a[3:7])
		if v>>22 != 8 || v&0x3fffff >= 4194303 {
			continue
		}
		i := v & 0x3fffff
		if old, ok := found[i]; ok && old.Address != src.String() {
			return nil, fmt.Errorf("duplicate instance %d at multiple addresses", i)
		}
		found[i] = Device{Address: src.String(), Instance: i}
	}
	out := make([]Device, 0, len(found))
	for _, v := range found {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Instance < out[j].Instance })
	return out, nil
}
func property(ctx context.Context, local, address string, t uint16, i uint32, prop uint32) (any, error) {
	c, close, e := open(ctx, local)
	if e != nil {
		return nil, e
	}
	defer close()
	dst, e := net.ResolveUDPAddr("udp4", address)
	if e != nil {
		return nil, e
	}
	req := []byte{0, 5, 1, 12, 0x0c}
	req = append(req, oid(t, i)...)
	req = append(req, uintTag(1, prop)...)
	if _, e = c.WriteToUDP(frame(req, false), dst); e != nil {
		return nil, e
	}
	b := make([]byte, 2048)
	for {
		n, src, e := c.ReadFromUDP(b)
		if e != nil {
			return nil, e
		}
		if !src.IP.Equal(dst.IP) || src.Port != dst.Port {
			continue
		}
		a, e := unpack(b[:n])
		if e != nil {
			continue
		}
		if len(a) < 3 || a[1] != 1 {
			continue
		}
		if a[0]>>4 == 5 || a[0]>>4 == 6 || a[0]>>4 == 7 {
			return nil, fmt.Errorf("BACnet error/reject/abort: %x", a)
		}
		if a[0] != 0x30 || a[2] != 12 {
			return nil, errors.New("segmented or unsupported response")
		}
		a = a[3:]
		if len(a) < 7 || a[0] != 0x0c || binary.BigEndian.Uint32(a[1:5]) != uint32(t)<<22|i {
			return nil, errors.New("object mismatch")
		}
		a = a[5:]
		p, rest, e := contextUint(a, 1)
		if e != nil || p != prop {
			return nil, errors.New("property mismatch")
		}
		if len(rest) < 3 || rest[0] != 0x3e || rest[len(rest)-1] != 0x3f {
			return nil, errors.New("invalid value wrapper")
		}
		return scalar(rest[1 : len(rest)-1])
	}
}
func contextUint(b []byte, tag byte) (uint32, []byte, error) {
	if len(b) < 2 || b[0]>>4 != tag || b[0]&8 == 0 {
		return 0, nil, errors.New("bad context tag")
	}
	n := int(b[0] & 7)
	if n < 1 || n > 4 || len(b) < n+1 {
		return 0, nil, errors.New("bad unsigned")
	}
	var v uint32
	for _, x := range b[1 : n+1] {
		v = v<<8 | uint32(x)
	}
	return v, b[n+1:], nil
}
func scalar(b []byte) (any, error) {
	if len(b) == 0 {
		return nil, errors.New("missing scalar")
	}
	tag, n := b[0]>>4, int(b[0]&7)
	if b[0]&8 != 0 {
		return nil, errors.New("context value")
	}
	if tag == 1 && len(b) == 1 && n <= 1 {
		return n == 1, nil
	}
	if n > 4 || len(b) != n+1 {
		return nil, errors.New("unsupported value length")
	}
	v := uint32(0)
	for _, x := range b[1:] {
		v = v<<8 | uint32(x)
	}
	switch tag {
	case 2, 9:
		if n > 0 {
			return v, nil
		}
	case 3:
		if n > 0 {
			shift := uint(32 - 8*n)
			return int32(v<<shift) >> shift, nil
		}
	case 4:
		if n == 4 {
			f := math.Float32frombits(v)
			if !math.IsNaN(float64(f)) && !math.IsInf(float64(f), 0) {
				return float64(f), nil
			}
		}
	case 12:
		if n == 4 {
			return v, nil
		}
	}
	return nil, errors.New("unsupported application value")
}
func Poll(ctx context.Context, local string, d Device) (map[string]any, error) {
	if e := d.validate(); e != nil {
		return nil, e
	}
	id, e := property(ctx, local, d.Address, 8, d.Instance, 75)
	if e != nil {
		return nil, e
	}
	if id != uint32(8<<22|d.Instance) {
		return nil, errors.New("device identity mismatch")
	}
	values := map[string]any{}
	for _, p := range d.Points {
		v, e := property(ctx, local, d.Address, p.Type, p.Instance, 85)
		if e != nil {
			return nil, fmt.Errorf("point %s: %w", p.Name, e)
		}
		values[p.Name] = v
	}
	if len(values) == 0 {
		return nil, errors.New("empty point table")
	}
	return values, nil
}
