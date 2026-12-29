// SPDX-License-Identifier: MIT
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"io"
	"math"
	"net"
	"os"

	"strings"
	"sync"
	"time"
)

type WriteRule struct {
	Type       string  `json:"type"`
	Min        float64 `json:"min"`
	Max        float64 `json:"max"`
	Priorities []int   `json:"priorities"`
}
type writeParams struct {
	Point    string `json:"point"`
	Value    any    `json:"value"`
	Priority int    `json:"priority"`
}
type command struct {
	Method string      `json:"method"`
	Params writeParams `json:"params"`
}
type controlResult struct {
	Result  string         `json:"result"`
	Message string         `json:"message,omitempty"`
	Values  map[string]any `json:"values,omitempty"`
}

// Platform ACK contract: result=0 confirmed; result=1 not confirmed.
func (r controlResult) MarshalJSON() ([]byte, error) {
	code := 1
	errcode := "not_confirmed"
	if r.Result == "success" {
		code = 0
		errcode = ""
	}
	return json.Marshal(struct {
		Result  int            `json:"result"`
		Errcode string         `json:"errcode,omitempty"`
		Message string         `json:"message,omitempty"`
		Values  map[string]any `json:"values,omitempty"`
	}{code, errcode, r.Message, r.Values})
}

type controller struct {
	sessionMu sync.Mutex
	clients   map[string]mqtt.Client

	mu   sync.Mutex
	seen map[string]bool
}

func encodeWrite(r WriteRule, v any, release bool) ([]byte, error) {
	if release {
		return []byte{0}, nil
	}
	if r.Type == "boolean" {
		b, ok := v.(bool)
		if !ok {
			return nil, errors.New("boolean required")
		}
		if b {
			return []byte{0x11}, nil
		}
		return []byte{0x10}, nil
	}
	f, ok := v.(float64)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) || r.Min > r.Max || f < r.Min || f > r.Max {
		return nil, errors.New("value outside configured range")
	}
	b := make([]byte, 5)
	switch r.Type {
	case "real":
		if math.Abs(f) > math.MaxFloat32 {
			return nil, errors.New("real overflow")
		}
		b[0] = 0x44
		binary.BigEndian.PutUint32(b[1:], math.Float32bits(float32(f)))
	case "unsigned", "enumerated":
		if f < 0 || f > math.MaxUint32 || math.Trunc(f) != f {
			return nil, errors.New("unsigned integer required")
		}
		b[0] = 0x24
		if r.Type == "enumerated" {
			b[0] = 0x94
		}
		binary.BigEndian.PutUint32(b[1:], uint32(f))
	case "signed":
		if f < math.MinInt32 || f > math.MaxInt32 || math.Trunc(f) != f {
			return nil, errors.New("signed integer required")
		}
		b[0] = 0x34
		binary.BigEndian.PutUint32(b[1:], uint32(int32(f)))
	default:
		return nil, errors.New("unsupported write type")
	}
	return b, nil
}
func writeProperty(ctx context.Context, local string, d Device, p Point, value []byte, priority int) error {
	c, done, e := open(ctx, local)
	if e != nil {
		return e
	}
	defer done()
	dst, e := net.ResolveUDPAddr("udp4", d.Address)
	if e != nil {
		return e
	}
	a := []byte{0, 5, 2, 15, 0x0c}
	a = append(a, oid(p.Type, p.Instance)...)
	a = append(a, uintTag(1, 85)...)
	a = append(a, 0x3e)
	a = append(a, value...)
	a = append(a, 0x3f)
	a = append(a, uintTag(4, uint32(priority))...)
	if _, e = c.WriteToUDP(frame(a, false), dst); e != nil {
		return e
	}
	buf := make([]byte, 2048)
	for {
		n, src, e := c.ReadFromUDP(buf)
		if e != nil {
			return e
		}
		if !src.IP.Equal(dst.IP) || src.Port != dst.Port {
			continue
		}
		ack, e := unpack(buf[:n])
		if e != nil {
			continue
		}
		if len(ack) < 2 || ack[1] != 2 {
			continue
		}
		if !bytes.Equal(ack, []byte{0x20, 2, 15}) {
			return fmt.Errorf("write unconfirmed: %x", ack)
		}
		return nil
	}
}
func (h *connector) execute(ctx context.Context, number, id string, payload []byte) controlResult {
	if h.control == nil {
		h.control = &controller{seen: map[string]bool{}}
	}
	h.control.mu.Lock()
	defer h.control.mu.Unlock()
	key := number + "/" + id
	if id == "" || h.control.seen[key] {
		return controlResult{Result: "failed", Message: "duplicate or empty message ID"}
	}
	if len(h.control.seen) >= 10000 {
		return controlResult{Result: "failed", Message: "dedup capacity reached; restart requires operator review"}
	}
	journal := os.Getenv("CONTROL_DEDUP_FILE")
	if journal == "" {
		return controlResult{Result: "failed", Message: "CONTROL_DEDUP_FILE required for writes"}
	}
	f, err := os.OpenFile(journal, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return controlResult{Result: "failed", Message: "dedup journal unavailable"}
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 2<<20))
	if err != nil || len(data) >= 2<<20 {
		return controlResult{Result: "failed", Message: "dedup journal full or unreadable"}
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
	if strings.Contains("\n"+string(data), "\n"+digest+"\n") {
		return controlResult{Result: "failed", Message: "duplicate journaled message"}
	}
	if _, err = f.WriteString(digest + "\n"); err != nil {
		return controlResult{Result: "failed", Message: "dedup journal write failed"}
	}
	if err = f.Sync(); err != nil {
		return controlResult{Result: "failed", Message: "dedup journal sync failed"}
	}
	h.control.seen[key] = true
	var cmd command
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	if e := dec.Decode(&cmd); e != nil {
		return controlResult{Result: "failed", Message: "invalid command"}
	}
	if cmd.Method != "write_property" && cmd.Method != "release_property" {
		return controlResult{Result: "failed", Message: "unsupported method"}
	}
	bs, e := h.bindings(ctx)
	if e != nil {
		return controlResult{Result: "failed", Message: "binding lookup failed"}
	}
	var b *binding
	for i := range bs {
		if bs[i].number == number {
			if b != nil {
				return controlResult{Result: "failed", Message: "ambiguous binding"}
			}
			b = &bs[i]
		}
	}
	if b == nil || !b.policy.WriteEnabled {
		return controlResult{Result: "failed", Message: "write disabled or unbound"}
	}
	r, ok := b.policy.Rules[cmd.Params.Point]
	allowed := false
	for _, p := range r.Priorities {
		if p == cmd.Params.Priority {
			allowed = true
		}
	}
	if !ok || !allowed || cmd.Params.Priority < 1 || cmd.Params.Priority > 16 || cmd.Params.Priority == 6 {
		return controlResult{Result: "failed", Message: "point or priority denied (6 reserved)"}
	}
	var point *Point
	for i := range b.device.Points {
		if b.device.Points[i].Name == cmd.Params.Point {
			point = &b.device.Points[i]
		}
	}
	if point == nil {
		return controlResult{Result: "failed", Message: "unknown point"}
	}
	value, e := encodeWrite(r, cmd.Params.Value, cmd.Method == "release_property")
	if e != nil {
		return controlResult{Result: "failed", Message: e.Error()}
	}
	if _, e = Poll(ctx, b.local, b.device); e != nil {
		return controlResult{Result: "failed", Message: "pre-write identity/read failed"}
	}
	fresh, err := h.bindings(ctx)
	if err != nil {
		return controlResult{Result: "failed", Message: "authorization recheck failed"}
	}
	stable := false
	for _, n := range fresh {
		old, _ := json.Marshal(b.policy)
		now, _ := json.Marshal(n.policy)
		if n.id == b.id && n.number == b.number && n.user == b.user && n.password == b.password && bytes.Equal(old, now) {
			stable = true
		}
	}
	if !stable {
		return controlResult{Result: "failed", Message: "binding changed"}
	}
	if e = writeProperty(ctx, b.local, b.device, *point, value, cmd.Params.Priority); e != nil {
		return controlResult{Result: "failed", Message: "write unconfirmed; do not retry automatically"}
	}
	values, e := Poll(ctx, b.local, b.device)
	if e != nil {
		return controlResult{Result: "failed", Message: "write acknowledged but independent readback failed"}
	}
	if cmd.Method == "write_property" {
		actual, _ := json.Marshal(values[point.Name])
		want, _ := json.Marshal(cmd.Params.Value)
		if string(actual) != string(want) {
			return controlResult{Result: "failed", Message: "write acknowledged but effective value differs", Values: values}
		}
	}
	raw, _ := json.Marshal(values)
	if e = h.publishBound(ctx, *b, raw); e != nil {
		return controlResult{Result: "failed", Message: "readback obtained but telemetry publish failed", Values: values}
	}
	return controlResult{Result: "success", Values: values}
}
func (h *connector) runControl(ctx context.Context, plugin string) {
	type session struct {
		number, user, password string
		client                 mqtt.Client
	}
	sessions := map[string]session{}
	defer func() {
		for _, s := range sessions {
			s.client.Disconnect(100)
		}
	}()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		bs, e := h.bindings(ctx)
		if e == nil {
			keep := map[string]bool{}
			for _, b := range bs {

				if strings.ContainsAny(b.number, "/+#") || b.number == "" {
					continue
				}
				keep[b.id] = true
				if old, ok := sessions[b.id]; ok {
					if old.number == b.number && old.user == b.user && old.password == b.password {
						continue
					}
					old.client.Disconnect(100)
					delete(sessions, b.id)
				}
				number := b.number
				opts := mqtt.NewClientOptions().AddBroker(h.broker).SetClientID("campus-control-" + b.id).SetUsername(b.user).SetPassword(b.password).SetConnectTimeout(3 * time.Second).SetAutoReconnect(true).SetCleanSession(true).SetOrderMatters(false)
				opts.OnConnect = func(c mqtt.Client) {
					sub := c.Subscribe("plugin/"+plugin+"/devices/command/"+number+"/+", 1, func(c mqtt.Client, m mqtt.Message) {
						parts := strings.Split(m.Topic(), "/")
						if len(parts) != 6 || m.Retained() {
							return
						}
						r := h.execute(ctx, number, parts[5], m.Payload())
						raw, _ := json.Marshal(r)
						t := c.Publish("devices/command/response/"+parts[5], 1, false, raw)
						t.WaitTimeout(3 * time.Second)
					})
					if !sub.WaitTimeout(3*time.Second) || sub.Error() != nil {
						c.Disconnect(0)
						return
					}
					if token, ok := sub.(*mqtt.SubscribeToken); !ok || token.Result()["plugin/"+plugin+"/devices/command/"+number+"/+"] != 1 {
						c.Disconnect(0)
					}
				}
				client := mqtt.NewClient(opts)
				t := client.Connect()
				if !t.WaitTimeout(4*time.Second) || t.Error() != nil {
					client.Disconnect(0)
					continue
				}
				sessions[b.id] = session{b.number, b.user, b.password, client}
				h.control.sessionMu.Lock()
				h.control.clients[b.id] = client
				h.control.sessionMu.Unlock()
			}
			for id, s := range sessions {
				if !keep[id] {
					s.client.Disconnect(100)
					delete(sessions, id)
					h.control.sessionMu.Lock()
					delete(h.control.clients, id)
					h.control.sessionMu.Unlock()
				}
			}
		} else {
			for id, s := range sessions {
				s.client.Disconnect(100)
				delete(sessions, id)
			}
			h.control.sessionMu.Lock()
			h.control.clients = map[string]mqtt.Client{}
			h.control.sessionMu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
func (h *connector) publishBound(ctx context.Context, b binding, payload []byte) error {
	if h.control != nil {
		h.control.sessionMu.Lock()
		c := h.control.clients[b.id]
		h.control.sessionMu.Unlock()
		if c != nil {
			opts := c.OptionsReader()
			if opts.Username() != b.user || opts.Password() != b.password {
				return errors.New("control MQTT credentials changing; retry with new message ID only after review")
			}
			t := c.Publish("devices/telemetry", 1, false, payload)
			if !t.WaitTimeout(4 * time.Second) {
				return errors.New("telemetry PUBACK timeout")
			}
			return t.Error()
		}
	}
	if b.policy.WriteEnabled {
		return errors.New("control session unavailable; no short-lived credential takeover")
	}
	return publish(ctx, h.broker, b.id, b.user, b.password, payload)
}
