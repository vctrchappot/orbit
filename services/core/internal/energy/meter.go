package energy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

// Meters are asked over their own local interface, never through a cloud.
const (
	Shelly        = "shelly"
	Tasmota       = "tasmota"
	MyStrom       = "mystrom"
	HomeAssistant = "homeassistant"
)

var (
	channelRE = regexp.MustCompile(`^[0-7]$`)
	entityRE  = regexp.MustCompile(`^sensor\.[a-z0-9_]{1,200}$`)
	hostRE    = regexp.MustCompile(`^[A-Za-z0-9.:\[\]-]{1,253}$`)
)

// CleanMeter checks the settings of a meter and brings them into one form.
func CleanMeter(m model.EnergyMeter) (model.EnergyMeter, error) {
	m.HasToken = false
	m.Address, m.Entity = strings.TrimRight(strings.TrimSpace(m.Address), "/"), strings.TrimSpace(m.Entity)
	if !strings.Contains(m.Address, "://") {
		m.Address = "http://" + m.Address
	}
	u, err := url.Parse(m.Address)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !hostRE.MatchString(u.Host) || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return m, errors.New("give the address of the meter in your network, for example 192.168.1.40")
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && !local(ip) {
		return m, errNotLocal
	}
	m.Address = u.Scheme + "://" + strings.ToLower(u.Host)
	switch m.Kind {
	case Shelly:
		if m.Entity == "" {
			m.Entity = "0"
		}
		if !channelRE.MatchString(m.Entity) {
			return m, errors.New("the channel is a number from 0 to 7")
		}
	case HomeAssistant:
		if !entityRE.MatchString(m.Entity) {
			return m, errors.New("give the entity of the power sensor, for example sensor.desk_power")
		}
	case Tasmota, MyStrom:
		m.Entity = ""
	default:
		return m, errors.New("unknown kind of meter")
	}
	return m, nil
}

var errNotLocal = errors.New("the meter must be in your own network or tailnet")

var tailnet = netip.MustParsePrefix("100.64.0.0/10")

func local(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsPrivate() || ip.IsLoopback() || tailnet.Contains(ip)
}

// client looks at the address after the name was resolved, so that no name can
// lead a request out of the network. It follows no redirects.
var client = &http.Client{
	Timeout: 5 * time.Second,
	Transport: &http.Transport{
		DialContext: (&net.Dialer{Timeout: 3 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
			if ap, err := netip.ParseAddrPort(address); err != nil || !local(ap.Addr()) {
				return errNotLocal
			}
			return nil
		}}).DialContext,
		MaxIdleConnsPerHost: 1,
		IdleConnTimeout:     30 * time.Second,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func get(ctx context.Context, address, token string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := client.Do(req)
	if errors.Is(err, errNotLocal) {
		return errNotLocal
	}
	if err != nil {
		return errors.New("the meter does not answer at this address")
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		if token != "" {
			return errors.New("the token was refused")
		}
		return errors.New("the meter asks for a password; connect it through Home Assistant instead")
	case res.StatusCode == http.StatusNotFound:
		return errors.New("nothing was found there; check the kind and the channel or entity")
	case res.StatusCode != http.StatusOK:
		return fmt.Errorf("the meter answered with status %d", res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(out); err != nil {
		return errors.New("the answer is not from this kind of meter")
	}
	return nil
}

var errNoPower = errors.New("this device does not measure power")

// ReadMeter asks a meter for the power it sees now.
func ReadMeter(ctx context.Context, m model.EnergyMeter, token string) (float64, error) {
	var watts *float64
	switch m.Kind {
	case Shelly:
		var about struct {
			Gen int `json:"gen"`
		}
		if err := get(ctx, m.Address+"/shelly", "", &about); err != nil {
			return 0, err
		}
		if about.Gen < 2 {
			var v struct {
				Power *float64 `json:"power"`
			}
			if err := get(ctx, m.Address+"/meter/"+m.Entity, "", &v); err != nil {
				return 0, err
			}
			watts = v.Power
			break
		}
		var v struct {
			Power *float64 `json:"apower"`
		}
		// Plugs and relays are switches; meters without a relay are PM1.
		err := get(ctx, m.Address+"/rpc/Switch.GetStatus?id="+m.Entity, "", &v)
		if err != nil || v.Power == nil {
			err = get(ctx, m.Address+"/rpc/PM1.GetStatus?id="+m.Entity, "", &v)
		}
		if err != nil {
			return 0, err
		}
		watts = v.Power
	case Tasmota:
		var v struct {
			Status struct {
				Energy struct {
					Power *float64 `json:"Power"`
				} `json:"ENERGY"`
			} `json:"StatusSNS"`
		}
		if err := get(ctx, m.Address+"/cm?cmnd=Status%208", "", &v); err != nil {
			return 0, err
		}
		watts = v.Status.Energy.Power
	case MyStrom:
		var v struct {
			Power *float64 `json:"power"`
		}
		if err := get(ctx, m.Address+"/report", "", &v); err != nil {
			return 0, err
		}
		watts = v.Power
	case HomeAssistant:
		var v struct {
			State      string `json:"state"`
			Attributes struct {
				Unit string `json:"unit_of_measurement"`
			} `json:"attributes"`
		}
		if err := get(ctx, m.Address+"/api/states/"+m.Entity, token, &v); err != nil {
			return 0, err
		}
		n, err := strconv.ParseFloat(v.State, 64)
		if err != nil {
			return 0, errors.New("Home Assistant has no value for this sensor right now")
		}
		switch v.Attributes.Unit {
		case "W":
		case "kW":
			n *= 1000
		default:
			return 0, errors.New("this sensor does not measure watts")
		}
		watts = &n
	default:
		return 0, errors.New("unknown kind of meter")
	}
	switch {
	case watts == nil:
		return 0, errNoPower
	case math.IsNaN(*watts) || *watts < 0 || *watts > maxWatts:
		return 0, fmt.Errorf("the meter reports %g W, which cannot be right", *watts)
	}
	return *watts, nil
}
