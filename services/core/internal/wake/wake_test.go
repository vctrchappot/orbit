package wake

import (
	"context"
	"log/slog"
	"net"
	"reflect"
	"testing"

	"github.com/vctr/compute-hub/services/core/internal/db"
	"github.com/vctr/compute-hub/services/core/internal/hub"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
)

type sent struct{ targets []string }

func (s *sent) Send(mac, broadcast string, _ int) (string, error) {
	s.targets = append(s.targets, broadcast)
	return mac, nil
}

func device(mac string, iface model.NetInterface) model.Device {
	return model.Device{MACAddress: mac, OS: "windows", Metrics: &model.DeviceMetrics{Interfaces: []model.NetInterface{iface}}}
}

var wired = model.NetInterface{Name: "Ethernet", Kind: model.NetEthernet, MAC: "AA:BB:CC:00:00:01", Wake: "enabled",
	IPv4: []model.NetAddress{{IP: "192.168.1.20", Prefix: 24}}}

func TestTargets(t *testing.T) {
	d := &Dispatcher{Broadcast: "255.255.255.255"}
	dev := device(wired.MAC, wired)
	if got, want := d.Targets(dev), []string{"255.255.255.255", "192.168.1.255"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
	dev.BroadcastAddress = "10.0.0.255"
	if got := d.Targets(dev); !reflect.DeepEqual(got, []string{"10.0.0.255"}) {
		t.Errorf("a configured address is used alone, got %v", got)
	}
}

func TestDiagnoseNetwork(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, ":memory:", slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	_, lan, _ := net.ParseCIDR("192.168.1.0/24")
	_, other, _ := net.ParseCIDR("10.0.0.0/24")
	for name, tc := range map[string]struct {
		local []*net.IPNet
		want  string
	}{"same network": {[]*net.IPNet{lan}, "ok"}, "elsewhere": {[]*net.IPNet{other}, "fail"}} {
		d := &Dispatcher{Store: store.New(sqlDB), Hub: hub.New(slog.Default()), Sender: &sent{}, LocalNets: func() []*net.IPNet { return tc.local }}
		got := ""
		for _, c := range d.Diagnose(ctx, device(wired.MAC, wired), nil) {
			if c.ID == "network" {
				got = c.Status
			}
		}
		if got != tc.want {
			t.Errorf("%s: network check = %q want %q", name, got, tc.want)
		}
	}
}
