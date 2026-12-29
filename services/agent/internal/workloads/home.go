package workloads

import (
	"context"
	"log/slog"
	"net/netip"
	"slices"
	"sync"
)

// tailnetRange has the addresses that Tailscale gives out.
var tailnetRange = netip.MustParsePrefix("100.64.0.0/10")

// Home opens single ports of workloads beyond the tailnet, when an administrator
// asked for it and the owner of the device allows it: to the network that the device
// is connected to, or to everybody. It changes neither firewall nor router.
type Home struct {
	*Relay
	// Allowed is what the owner of the device permits: nothing, ReachHome or ReachPublic.
	Allowed string
	// networks are the device's present addresses with their networks.
	networks func(context.Context) []netip.Prefix

	mu    sync.Mutex
	known map[netip.Addr]netip.Prefix
}

// NewHome remembers its ports in path like NewRelay.
func NewHome(path, allowed string, networks func(context.Context) []netip.Prefix, logger *slog.Logger) *Home {
	h := &Home{Relay: NewRelay(path, logger), Allowed: allowed, networks: networks, known: map[netip.Addr]netip.Prefix{}}
	h.lacks = "This device has no address on a home network"
	h.permit = func(w Access) bool { return w.Reach != "" && ReachAllowed(allowed, w.Reach) }
	h.pick = func(w Access, addrs []netip.Addr) []netip.Addr {
		return slices.DeleteFunc(slices.Clone(addrs), func(a netip.Addr) bool { return w.Reach != ReachPublic && !a.IsPrivate() })
	}
	h.admit = func(w Access, at, client netip.Addr) bool {
		if w.Reach == ReachPublic {
			return true
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		// What a router passes on from the internet has the address of its sender.
		return client.IsPrivate() && h.known[at].Contains(client)
	}
	h.moved = func(ctx context.Context) bool {
		h.Relay.mu.Lock()
		before, any := h.addrs, len(h.wanted) > 0
		h.Relay.mu.Unlock()
		if !any {
			return false
		}
		now, _ := h.Addresses(ctx)
		return !slices.Equal(before, now)
	}
	return h
}

// Addresses are those on networks that the device is connected to itself.
func (h *Home) Addresses(ctx context.Context) ([]netip.Addr, error) {
	known, out := map[netip.Addr]netip.Prefix{}, []netip.Addr{}
	for _, p := range h.networks(ctx) {
		// IPv4 only: other devices change their IPv6 addresses all the time.
		if a := p.Addr(); a.Is4() && !a.IsLoopback() && !a.IsLinkLocalUnicast() && !tailnetRange.Contains(a) && known[a] == (netip.Prefix{}) {
			known[a] = p.Masked()
			out = append(out, a)
		}
	}
	h.mu.Lock()
	h.known = known
	h.mu.Unlock()
	return out, nil
}

// refusedReach is what people read when the owner did not allow it.
const refusedReach = "The owner of this device has not allowed this. Allow it there with: compute-hub-agent configure --workload-reach "

// Sync opens exactly the ports that reach further than the tailnet and says for each
// one why it is not open, or nothing.
func (h *Home) Sync(ctx context.Context, ways []Access) (addrs []netip.Addr, outside map[Door]string) {
	outside = map[Door]string{}
	var open []Access
	for _, w := range ways {
		switch {
		case !ReachAllowed(h.Allowed, w.Reach):
			outside[w.Door()] = refusedReach + w.Reach
		default:
			open = append(open, w)
		}
	}
	addrs, _ = h.Addresses(ctx)
	for _, res := range h.Set(addrs, open) {
		outside[res.Door()] = res.Error
	}
	return addrs, outside
}
