package store

import (
	"context"
	"net"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

var (
	netKinds  = []string{"ethernet", "wifi", "tailscale", "virtual", "other"}
	wakeModes = []string{"", "enabled", "disabled"}
)

func validMAC(s string) string {
	hw, err := net.ParseMAC(strings.TrimSpace(s))
	if err != nil || len(hw) != 6 {
		return ""
	}
	return strings.ToUpper(hw.String())
}

// SanitizeInterfaces bounds and validates the agent's network report.
func SanitizeInterfaces(in []model.NetInterface) []model.NetInterface {
	var out []model.NetInterface
	for _, i := range in {
		if len(out) >= 24 {
			break
		}
		i.Name = clip(i.Name, 80)
		if !slices.Contains(netKinds, i.Kind) {
			i.Kind = "other"
		}
		if !slices.Contains(wakeModes, i.Wake) {
			i.Wake = ""
		}
		i.MAC = validMAC(i.MAC)
		var addrs []model.NetAddress
		for _, a := range i.IPv4 {
			if net.ParseIP(a.IP).To4() == nil || a.Prefix < 0 || a.Prefix > 32 || len(addrs) >= 8 {
				continue
			}
			if net.ParseIP(a.Broadcast).To4() == nil {
				a.Broadcast = ""
			}
			addrs = append(addrs, a)
		}
		i.IPv4 = addrs
		out = append(out, i)
	}
	return out
}

// refineWakeMAC follows the adapter the agent recommends, without ever touching
// an address the owner typed and without trading a cable for Wi-Fi.
func (s *Store) refineWakeMAC(ctx context.Context, cur model.Device, reported string, ifaces []model.NetInterface) error {
	next := validMAC(reported)
	current := strings.ToUpper(cur.MACAddress)
	if next == "" || next == current {
		return nil
	}
	kind := func(mac string) string {
		for _, i := range ifaces {
			if i.MAC == mac {
				return i.Kind
			}
		}
		return ""
	}
	private := func(mac string) bool {
		hw, err := net.ParseMAC(mac)
		return err == nil && hw[0]&0x02 != 0
	}
	switch {
	case current == "":
	case kind(next) == model.NetEthernet && kind(current) != model.NetEthernet:
	case private(current) && kind(current) == "" && kind(next) == model.NetWiFi: // rotated private address
	default:
		return nil
	}
	_, err := s.db.ExecContext(ctx, `UPDATE devices SET mac_address = ?, updated_at = ? WHERE id = ? AND mac_source = 'auto'`,
		next, formatTime(time.Now().UTC()), cur.ID)
	return err
}

// ExpireWakeRequests marks wakes that never led to a reconnect and returns the
// devices that were still shown as waking.
func (s *Store) ExpireWakeRequests(ctx context.Context, cutoff time.Time) ([]string, error) {
	if _, err := s.db.ExecContext(ctx, `UPDATE wake_requests SET status = 'timed_out' WHERE status = 'sent' AND sent_at < ?`, formatTime(cutoff)); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM devices WHERE status = 'waking' AND NOT EXISTS
		(SELECT 1 FROM wake_requests w WHERE w.device_id = devices.id AND w.status = 'sent')`)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		if err := s.SetDeviceStatus(ctx, id, model.StatusOffline, false); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

var machineIDRe = regexp.MustCompile(`^[a-f0-9]{32}$`)

func validMachineID(s string) string {
	if machineIDRe.MatchString(s) {
		return s
	}
	return ""
}
