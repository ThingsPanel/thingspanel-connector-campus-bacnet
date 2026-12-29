// SPDX-License-Identifier: MIT
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	sdk "github.com/thingspanel/device-connector-sdk-go"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

type connector struct {
	platform *sdk.PlatformClient
	broker   string
	wake     chan struct{}
	control  *controller
}

func (h *connector) FormConfig(context.Context) (sdk.FormConfig, error) {
	return sdk.FormConfig{Schema: map[string]any{"type": "object", "required": []string{"scope"}, "properties": map[string]any{"write_enabled": map[string]any{"type": "boolean", "default": false}, "write_rules": map[string]any{"type": "object", "title": "授权写点规则（name→类型/范围/优先级）"}, "points": map[string]any{"type": "array", "title": "共同只读点表（按厂商资料填写）", "items": map[string]any{"type": "object", "required": []string{"name", "object_type", "object_instance"}, "properties": map[string]any{"name": map[string]any{"type": "string"}, "object_type": map[string]any{"type": "integer", "minimum": 0, "maximum": 1023}, "object_instance": map[string]any{"type": "integer", "minimum": 0, "maximum": 4194303}}}}, "scope": map[string]any{"type": "string", "title": "独立网络标识"}, "local": map[string]any{"type": "string", "default": "0.0.0.0:0"}, "broadcast": map[string]any{"type": "string", "title": "明确子网广播 IP:端口"}, "targets": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}}}, nil
}
func (h *connector) ListDevices(ctx context.Context, r sdk.DeviceListRequest) (sdk.DeviceListResponse, error) {
	var cfg Config
	if e := json.Unmarshal([]byte(r.Voucher), &cfg); e != nil {
		return sdk.DeviceListResponse{}, e
	}
	if cfg.Scope == "" {
		return sdk.DeviceListResponse{}, errors.New("scope required")
	}
	ds, e := Discover(ctx, cfg)
	if e != nil {
		return sdk.DeviceListResponse{}, e
	}
	out := sdk.DeviceListResponse{Total: len(ds), List: []sdk.DiscoveredDevice{}}
	page, size := r.Page, r.PageSize
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 100 {
		size = 100
	}
	for i, d := range ds {
		if i/size != page-1 {
			continue
		}
		d.Points = cfg.Points
		b, _ := json.Marshal(d)
		out.List = append(out.List, sdk.DiscoveredDevice{DeviceNumber: cfg.Scope + ":" + strconv.FormatUint(uint64(d.Instance), 10), DeviceName: fmt.Sprintf("BACnet %d", d.Instance), ProtocolConfig: string(b)})
	}
	return out, nil
}
func (h *connector) OnEvent(context.Context, sdk.EventNotification) error {
	select {
	case h.wake <- struct{}{}:
	default:
	}
	return nil
}
func (h *connector) OnCommand(context.Context, sdk.CommandRequest) (sdk.CommandResponse, error) {
	return sdk.CommandResponse{OK: false, Message: "HTTP control disabled; use authorized per-device MQTT commands"}, nil
}
func object(v any) (map[string]any, error) {
	switch x := v.(type) {
	case map[string]any:
		return x, nil
	case string:
		var m map[string]any
		e := json.Unmarshal([]byte(x), &m)
		return m, e
	}
	return nil, errors.New("expected JSON object")
}

type binding struct {
	id, user, password, local string
	device                    Device
	number                    string
	policy                    Config
}

func (h *connector) bindings(ctx context.Context) ([]binding, error) {
	raw, e := h.platform.ServiceAccessList(ctx)
	if e != nil {
		return nil, e
	}
	var rows []map[string]any
	if e = json.Unmarshal(raw, &rows); e != nil {
		return nil, e
	}
	out := []binding{}
	seen := map[string]bool{}
	for _, row := range rows {
		base, e := object(row["voucher"])
		if e != nil {
			return nil, e
		}
		items, ok := row["devices"].([]any)
		if !ok {
			return nil, errors.New("access point devices missing")
		}
		for _, item := range items {
			dev, e := object(item)
			if e != nil {
				return nil, e
			}
			id, _ := dev["id"].(string)
			if id == "" || seen[id] {
				return nil, errors.New("missing or repeated binding id")
			}
			seen[id] = true
			cfg, e := object(dev["protocol_config"])
			if e != nil {
				return nil, e
			}
			merged := map[string]any{}
			for k, v := range base {
				merged[k] = v
			}
			for k, v := range cfg {
				merged[k] = v
			}
			if raw, ok := cfg["instance"]; !ok || raw == nil {
				return nil, errors.New("explicit device instance required")
			}
			if scope, _ := base["scope"].(string); scope == "" {
				return nil, errors.New("binding scope required")
			}
			b, _ := json.Marshal(merged)
			var c Config
			if e = json.Unmarshal(b, &c); e != nil {
				return nil, e
			}
			if e = c.Device.validate(); e != nil {
				return nil, e
			}
			voucher, e := object(dev["voucher"])
			if e != nil {
				return nil, e
			}
			user, _ := voucher["username"].(string)
			pass, _ := voucher["password"].(string)
			if user == "" {
				return nil, errors.New("bound MQTT username required")
			}
			c.WriteEnabled, _ = base["write_enabled"].(bool)
			c.Rules = nil
			if rules, ok := base["write_rules"]; ok {
				raw, _ := json.Marshal(rules)
				if err := json.Unmarshal(raw, &c.Rules); err != nil {
					return nil, err
				}
			}
			number, _ := dev["device_number"].(string)
			if number == "" && c.WriteEnabled {
				return nil, errors.New("writable binding requires platform device_number")
			}
			if number == "" {
				number = c.Scope + ":" + strconv.FormatUint(uint64(c.Instance), 10)
			}
			out = append(out, binding{id: id, user: user, password: pass, local: c.Local, device: c.Device, number: number, policy: c})
		}
	}
	return out, nil
}
func (h *connector) cycle(ctx context.Context) error {
	bs, e := h.bindings(ctx)
	if e != nil {
		return e
	}
	for _, b := range bs {
		values, e := Poll(ctx, b.local, b.device)
		if e != nil {
			slog.Warn("BACnet read failed", "device_id", b.id, "error", e)
			continue
		}
		// Re-read authoritative bindings before publishing; deleted/changed bindings cannot use the old snapshot.
		current, e := h.bindings(ctx)
		if e != nil {
			return e
		}
		valid := false
		for _, n := range current {
			x, _ := json.Marshal(n.device)
			y, _ := json.Marshal(b.device)
			if n.id == b.id && n.user == b.user && n.password == b.password && n.local == b.local && string(x) == string(y) {
				valid = true
			}
		}
		if !valid {
			continue
		}
		payload, e := json.Marshal(values)
		if e != nil {
			return e
		}
		if e = h.publishBound(ctx, b, payload); e != nil {
			return e
		}
	}
	return nil
}

// Minimal short-lived MQTT 3.1.1 client: CONNECT + QoS1 PUBLISH/PUBACK + DISCONNECT.
// No third-party MQTT implementation is included.
func str(s string) []byte { return append([]byte{byte(len(s) >> 8), byte(len(s))}, []byte(s)...) }
func packet(kind byte, b []byte) []byte {
	out := []byte{kind}
	n := len(b)
	for {
		v := byte(n % 128)
		n /= 128
		if n > 0 {
			v |= 128
		}
		out = append(out, v)
		if n == 0 {
			break
		}
	}
	return append(out, b...)
}
func publish(ctx context.Context, broker, id, user, password string, payload []byte) error {
	u, e := url.Parse(broker)
	if e != nil || u.Scheme != "tcp" || u.Host == "" {
		return errors.New("broker must be tcp://host:port (TLS not implemented)")
	}
	if len(user) > 65535 || len(password) > 65535 || len(id) > 60000 {
		return errors.New("MQTT string too long")
	}
	c, e := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", u.Host)
	if e != nil {
		return e
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	deadline := time.Now().Add(4 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	c.SetDeadline(deadline)
	flags := byte(0x82)
	if password != "" {
		flags |= 0x40
	}
	body := append(str("MQTT"), 4, flags, 0, 10)
	body = append(body, str("campus-"+id)...)
	body = append(body, str(user)...)
	if password != "" {
		body = append(body, str(password)...)
	}
	if _, e = c.Write(packet(0x10, body)); e != nil {
		return e
	}
	ack := make([]byte, 4)
	if _, e = io.ReadFull(c, ack); e != nil {
		return e
	}
	if string(ack) != string([]byte{0x20, 2, 0, 0}) {
		return errors.New("MQTT connection refused")
	}
	body = append(str("devices/telemetry"), 0, 1)
	body = append(body, payload...)
	if _, e = c.Write(packet(0x32, body)); e != nil {
		return e
	}
	if _, e = io.ReadFull(c, ack); e != nil {
		return e
	}
	if string(ack) != string([]byte{0x40, 2, 0, 1}) {
		return errors.New("MQTT PUBACK mismatch")
	}
	_, e = c.Write([]byte{0xe0, 0})
	return e
}
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	info := sdk.FromEnv()
	h := &connector{platform: sdk.NewPlatformClient(info, nil), broker: info.MQTTBroker, wake: make(chan struct{}, 1)}
	h.control = &controller{seen: map[string]bool{}, clients: map[string]mqtt.Client{}}
	go h.runControl(ctx, info.ServiceIdentifier)
	if info.ServiceIdentifier == "" || info.InstanceID == "" {
		slog.Error("connector runtime identity required")
		os.Exit(1)
	}
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			if e := h.cycle(ctx); e != nil {
				slog.Warn("collection failed", "error", e)
				if sdk.IsAuthFailure(e) {
					stop()
					return
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			case <-h.wake:
			}
		}
	}()
	if e := sdk.NewServer(info, h).Run(ctx); e != nil {
		slog.Error("server stopped", "error", e)
	}
}
