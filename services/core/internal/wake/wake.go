// Package wake sends Wake-on-LAN requests and explains why one may not work.
package wake

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/hub"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"github.com/vctr/compute-hub/services/core/internal/wol"
)

var (
	ErrNoMAC = errors.New("no MAC address is configured for this device; add its Ethernet MAC address in the device settings")
	ErrDemo  = errors.New("Wake-on-LAN is disabled for demo devices; enroll a real device first")
)

const limitedBroadcast = "255.255.255.255"

type Dispatcher struct {
	Store     *store.Store
	Hub       *hub.Hub
	Sender    wol.Sender
	Broadcast string // configured default
	Port      int
	// LocalNets returns the server's own subnets; replaceable in tests.
	LocalNets func() []*net.IPNet
}

// LocalNets lists the private IPv4 subnets this host is attached to.
func LocalNets() []*net.IPNet {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []*net.IPNet
	for _, i := range ifaces {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagBroadcast == 0 {
			continue
		}
		name := strings.ToLower(i.Name)
		if strings.HasPrefix(name, "docker") || strings.HasPrefix(name, "br-") || strings.HasPrefix(name, "veth") || strings.HasPrefix(name, "virbr") {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				if ip4 := n.IP.To4(); ip4 != nil && ip4.IsPrivate() {
					ones, _ := n.Mask.Size()
					mask := net.CIDRMask(ones, 32)
					out = append(out, &net.IPNet{IP: ip4.Mask(mask), Mask: mask})
				}
			}
		}
	}
	return out
}

func directed(n *net.IPNet) string {
	ip := n.IP.To4()
	if ip == nil {
		return ""
	}
	b := make(net.IP, 4)
	for i := range b {
		b[i] = ip[i] | ^n.Mask[i]
	}
	return b.String()
}

func sameNet(a, b []*net.IPNet) bool {
	for _, x := range a {
		for _, y := range b {
			if x.IP.Equal(y.IP) && x.Mask.String() == y.Mask.String() {
				return true
			}
		}
	}
	return false
}

func (d *Dispatcher) localNets() []*net.IPNet {
	if d.LocalNets != nil {
		return d.LocalNets()
	}
	return LocalNets()
}

// Targets are the broadcast addresses a magic packet goes to. An address set on
// the device is used alone; otherwise the default, the device's own subnets and
// the limited broadcast are all tried.
func (d *Dispatcher) Targets(dev model.Device) []string {
	if s := strings.TrimSpace(dev.BroadcastAddress); s != "" {
		return []string{s}
	}
	var out []string
	add := func(s string) {
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	add(d.Broadcast)
	for _, n := range dev.Subnets() {
		add(directed(n))
	}
	if len(out) == 0 {
		add(limitedBroadcast)
	}
	return out
}

// Peers are online agents on one of the target's subnets that can send the
// packet themselves. They cover a server that sits in another network segment.
func (d *Dispatcher) Peers(ctx context.Context, dev model.Device) []model.Device {
	nets := dev.Subnets()
	if len(nets) == 0 {
		return nil
	}
	all, err := d.Store.ListDevices(ctx)
	if err != nil {
		return nil
	}
	var out []model.Device
	for _, p := range all {
		if p.ID != dev.ID && p.Capabilities.WakeRelay && d.Hub.IsAgentConnected(p.ID) && sameNet(nets, p.Subnets()) {
			out = append(out, p)
		}
	}
	return out
}

// Result describes what was actually sent. It never claims the device woke.
type Result struct {
	Request    model.WakeRequest
	Broadcasts []string
	Relays     []string
}

// Wake sends the magic packet, records the request and marks the device waking.
func (d *Dispatcher) Wake(ctx context.Context, dev model.Device, userID *string, email string) (Result, error) {
	var res Result
	if dev.IsDemo {
		return res, ErrDemo
	}
	if strings.TrimSpace(dev.MACAddress) == "" {
		return res, ErrNoMAC
	}
	port := dev.WolPort
	if port < 1 || port > 65535 {
		port = d.Port
	}
	mac := dev.MACAddress
	var sendErr error
	for _, target := range d.Targets(dev) {
		norm, err := d.Sender.Send(dev.MACAddress, target, port)
		if err != nil {
			sendErr = err
			continue
		}
		mac = norm
		res.Broadcasts = append(res.Broadcasts, target)
	}
	for _, peer := range d.Peers(ctx, dev) {
		err := d.Hub.SendToAgent(ctx, peer.ID, map[string]any{
			"type":      "wake_relay",
			"timestamp": time.Now().UTC(),
			"payload":   map[string]any{"mac": mac, "broadcasts": d.Targets(dev), "port": port},
		})
		if err == nil {
			res.Relays = append(res.Relays, peer.Name)
		}
	}

	req := model.WakeRequest{
		DeviceID: dev.ID, RequestedByUserID: userID, RequestedByEmail: email,
		MACAddress: mac, BroadcastAddress: strings.Join(res.Broadcasts, ", "), Port: port,
		SentAt: time.Now().UTC(), Status: "sent",
	}
	failed := len(res.Broadcasts) == 0 && len(res.Relays) == 0
	if failed {
		req.Status = "failed"
		req.BroadcastAddress = strings.Join(d.Targets(dev), ", ")
		if sendErr == nil {
			sendErr = errors.New("magic packet could not be sent")
		}
		req.ErrorMessage = sendErr.Error()
	}
	saved, err := d.Store.CreateWakeRequest(ctx, req)
	if err != nil {
		return res, err
	}
	res.Request = saved
	d.Hub.Broadcast("wake.updated", saved)
	if failed {
		return res, sendErr
	}
	if dev.Status != model.StatusOnline {
		_ = d.Store.SetDeviceStatus(ctx, dev.ID, model.StatusWaking, false)
		if updated, err := d.Store.GetDevice(ctx, dev.ID); err == nil {
			d.Hub.Broadcast("device.updated", updated)
		}
	}
	return res, nil
}
