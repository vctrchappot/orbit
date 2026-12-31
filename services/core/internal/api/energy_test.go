package api

import (
	"context"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

func TestEnergyPeriods(t *testing.T) {
	zurich, err := time.LoadLocation("Europe/Zurich")
	if err != nil {
		t.Fatal(err)
	}
	// A Monday just after midnight in Zurich, still Sunday in UTC, one day
	// after the clocks went forward.
	now := time.Date(2026, 3, 29, 22, 30, 0, 0, time.UTC)
	for per, want := range map[string]struct {
		n           int
		last, first string
	}{
		"hour":  {24, "2026-03-30T00:00:00+02:00", "2026-03-29T00:00:00+01:00"},
		"day":   {30, "2026-03-30T00:00:00+02:00", "2026-03-01T00:00:00+01:00"},
		"week":  {12, "2026-03-30T00:00:00+02:00", "2026-01-12T00:00:00+01:00"},
		"month": {12, "2026-03-01T00:00:00+01:00", "2025-04-01T00:00:00+02:00"},
	} {
		e := energyBuckets(per, now, zurich)
		if len(e) != want.n+1 || e[want.n-1].Format(time.RFC3339) != want.last {
			t.Errorf("%s: %d buckets, last from %s", per, len(e)-1, e[want.n-1].Format(time.RFC3339))
		}
		if per != "hour" && e[0].Format(time.RFC3339) != want.first {
			t.Errorf("%s: first from %s", per, e[0].Format(time.RFC3339))
		}
		if !e[want.n].After(now) {
			t.Errorf("%s: now is outside", per)
		}
	}
	if energyBuckets("year", now, zurich) != nil {
		t.Error("unknown period accepted")
	}

	edges := []time.Time{time.Date(2026, 1, 1, 0, 0, 0, 0, zurich), time.Date(2026, 2, 1, 0, 0, 0, 0, zurich), time.Date(2026, 3, 1, 0, 0, 0, 0, zurich)}
	parts, priced := slicePrices(edges, []model.EnergyTariff{{From: "2026-01-15", CHFPerKWh: 0.30}, {From: "2026-02-10", CHFPerKWh: 0.20}}, zurich)
	if len(parts) != 3 || priced[0] != (pricedSlice{0, 0.30}) || priced[1] != (pricedSlice{1, 0.30}) || priced[2] != (pricedSlice{1, 0.20}) || !parts[1].To.Equal(parts[2].From) || parts[2].From.In(zurich).Day() != 10 {
		t.Fatalf("%+v %+v", parts, priced)
	}
}

type energyAnswer struct {
	Report  energyReport `json:"report"`
	Now     *energyLive  `json:"now"`
	Devices []struct {
		DeviceID string      `json:"device_id"`
		Now      *energyLive `json:"now"`
		Total    energyUse   `json:"total"`
		PartsWh  float64     `json:"parts_wh"`
	} `json:"devices"`
	Settings   *model.EnergySettings `json:"settings"`
	MeterError string                `json:"meter_error"`
}

func TestEnergyOverTheAPI(t *testing.T) {
	ts, client, _, st := newTestServer(t)
	loginAsOwner(t, ts, client)
	ctx := context.Background()
	laptop := enrollAndConnect(t, ts, client, "Laptop", map[string]any{"actions": []string{}})
	desktop := enrollAndConnect(t, ts, client, "Desktop", map[string]any{"actions": []string{}})
	get := func(c *http.Client, path string) (out energyAnswer) {
		t.Helper()
		decodeBody(t, call(t, c, http.MethodGet, ts.URL+"/api/v1"+path, nil), http.StatusOK, &out)
		return out
	}

	laptop.send(t, "heartbeat", "", map[string]any{"cpu_usage_percent": 3, "power": map[string]any{"system_watts": 12.5, "system_source": "battery"}})
	desktop.send(t, "heartbeat", "", map[string]any{"cpu_usage_percent": 3, "power": map[string]any{"note": "no_sensor", "cpu_watts": 30},
		"gpus": []map[string]any{{"name": "RTX", "vendor": "nvidia", "power_watts": 20}}})
	soon(t, "the draw shows on the device", func() bool {
		d, _ := getDevice(t, client, ts, laptop.deviceID)
		return d.Metrics != nil && d.Metrics.Power != nil && *d.Metrics.Power.Watts == 12.5 && d.Metrics.Power.Kind == model.PowerSystem
	})

	hour := time.Now().UTC().Truncate(time.Hour)
	for _, b := range []struct {
		id, kind, state string
		watts           float64
	}{{laptop.deviceID, model.PowerSystem, model.EnergyIdle, 10}, {laptop.deviceID, model.PowerEstimate, model.EnergyLoad, 40}, {desktop.deviceID, model.PowerParts, model.EnergyLoad, 200}} {
		if err := st.AddEnergy(ctx, b.id, b.kind, b.state, hour.Add(-30*time.Minute), hour, b.watts, 20); err != nil {
			t.Fatal(err)
		}
	}
	all := get(client, "/energy?per=hour&tz=Europe/Zurich")
	if len(all.Report.Buckets) != 24 || all.Report.Total.Wh != 25 || all.Report.EstimatedWh != 20 || all.Report.Parts.Wh != 100 || all.Report.Cost != nil || all.Report.Buckets[22].Wh != 25 {
		t.Fatalf("parts are not the use of a device, and no price is no cost: %+v", all.Report)
	}
	for _, d := range all.Devices {
		if d.DeviceID == desktop.deviceID && (d.PartsWh != 100 || d.Total.Wh != 0 || d.Now == nil || d.Now.Kind != model.PowerParts || d.Now.Watts != 50) {
			t.Fatalf("%+v %+v", d, d.Now)
		}
	}
	decodeBody(t, call(t, client, http.MethodPut, ts.URL+"/api/v1/energy/tariffs", map[string]any{"tariffs": []map[string]any{{"from": "2020-01-01", "chf_per_kwh": 0.4}}}), http.StatusOK, nil)
	one := get(client, "/devices/"+laptop.deviceID+"/energy?per=day")
	if one.Report.Cost == nil || math.Abs(*one.Report.Cost-0.01) > 1e-9 || one.Report.Basis != "total" || one.Report.States["idle"].Wh != 5 || *one.Report.States["load"].AvgWatts != 40 || *one.Report.Total.MaxWatts != 40 || *one.Report.Total.AvgWatts != 25 {
		t.Fatalf("%+v", one.Report)
	}
	if parts := get(client, "/devices/"+desktop.deviceID+"/energy"); parts.Report.Basis != "parts" || parts.Report.States["load"].Wh != 100 || *parts.Report.Cost != 0 {
		t.Fatalf("%+v", parts.Report)
	}

	for _, bad := range []any{
		map[string]any{"tariffs": []map[string]any{{"from": "tomorrow", "chf_per_kwh": 0.2}}},
		map[string]any{"tariffs": []map[string]any{{"from": "2026-01-01", "chf_per_kwh": -1}}},
		map[string]any{"tariffs": []map[string]any{{"from": "2026-01-01", "chf_per_kwh": 1}, {"from": "2026-01-01", "chf_per_kwh": 2}}},
	} {
		decodeBody(t, call(t, client, http.MethodPut, ts.URL+"/api/v1/energy/tariffs", bad), http.StatusBadRequest, nil)
	}
	decodeBody(t, call(t, client, http.MethodGet, ts.URL+"/api/v1/energy?per=year", nil), http.StatusBadRequest, nil)
	decodeBody(t, call(t, client, http.MethodGet, ts.URL+"/api/v1/energy?tz=../etc", nil), http.StatusBadRequest, nil)
}

func TestEnergySettings(t *testing.T) {
	ts, client, _, _ := newTestServer(t)
	loginAsOwner(t, ts, client)
	a := enrollAndConnect(t, ts, client, "A", map[string]any{"actions": []string{}})
	b := enrollAndConnect(t, ts, client, "B", map[string]any{"actions": []string{}})
	_, viewer := addUser(t, ts, client, "viewer@example.com", model.RoleViewer)
	url := func(d testAgent, more string) string {
		return ts.URL + "/api/v1/devices/" + d.deviceID + "/energy" + more
	}

	seen := ""
	home := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"state":"55","attributes":{"unit_of_measurement":"W"}}`))
	}))
	defer home.Close()
	meter := map[string]any{"kind": "homeassistant", "address": home.URL, "entity": "sensor.a", "token": "top-secret"}
	var test struct{ Watts float64 }
	decodeBody(t, call(t, client, http.MethodPost, url(a, "/test"), meter), http.StatusOK, &test)
	if test.Watts != 55 || seen != "Bearer top-secret" {
		t.Fatal(test, seen)
	}
	decodeBody(t, call(t, client, http.MethodPut, url(a, ""), map[string]any{"idle_watts": 30, "max_watts": 200, "meter": meter}), http.StatusOK, nil)
	delete(meter, "token")
	decodeBody(t, call(t, client, http.MethodPost, url(a, "/test"), meter), http.StatusOK, nil) // uses the stored one
	decodeBody(t, call(t, client, http.MethodPut, url(b, ""), map[string]any{"meter": meter}), http.StatusConflict, nil)
	meter["entity"] = "sensor.b"
	decodeBody(t, call(t, client, http.MethodPost, url(b, "/test"), meter), http.StatusBadRequest, nil)
	other := httptest.NewServer(home.Config.Handler)
	defer other.Close()
	meter["address"], seen = other.URL, ""
	decodeBody(t, call(t, client, http.MethodPost, url(a, "/test"), meter), http.StatusBadRequest, nil)
	if seen != "" {
		t.Fatal("a stored token went to another address")
	}

	res := call(t, client, http.MethodGet, url(a, ""), nil)
	raw := readBody(t, res)
	if strings.Contains(raw, "top-secret") || !strings.Contains(raw, `"has_token":true`) {
		t.Fatal(raw)
	}
	if raw := readBody(t, call(t, viewer, http.MethodGet, url(a, ""), nil)); strings.Contains(raw, home.URL) || !strings.Contains(raw, `"meter_kind":"homeassistant"`) {
		t.Fatal("a viewer sees where the meter is", raw)
	}
	for _, c := range []struct{ method, url string }{{http.MethodPut, url(a, "")}, {http.MethodPost, url(a, "/test")}, {http.MethodPut, ts.URL + "/api/v1/energy/tariffs"}} {
		decodeBody(t, call(t, viewer, c.method, c.url, map[string]any{}), http.StatusForbidden, nil)
	}
	for _, bad := range []map[string]any{{"idle_watts": 30}, {"idle_watts": 50, "max_watts": 20}, {"idle_watts": 0, "max_watts": 20}, {"meter": map[string]any{"kind": "shelly", "address": "8.8.8.8"}}} {
		decodeBody(t, call(t, client, http.MethodPut, url(a, ""), bad), http.StatusBadRequest, nil)
	}
	// Agents cannot say what the server made of their values.
	b.send(t, "heartbeat", "", map[string]any{"cpu_usage_percent": 1, "Draw": map[string]any{"watts": 1, "kind": "wall"}})
	if d, _ := getDevice(t, client, ts, b.deviceID); d.Metrics.Power == nil || d.Metrics.Power.Watts != nil || d.Metrics.Power.Note != "agent_old" {
		t.Fatalf("%+v", d.Metrics.Power)
	}
}

func readBody(t *testing.T, res *http.Response) string {
	t.Helper()
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatal(res.StatusCode, err)
	}
	return string(b)
}

func TestGlobalTracking(t *testing.T) {
	ts, c, _, st := newTestServer(t)
	loginAsOwner(t, ts, c)
	url := ts.URL + "/api/v1/energy/tracking"
	decodeBody(t, call(t, c, "PUT", url, map[string]any{}), 400, nil)
	decodeBody(t, call(t, c, "PUT", url, map[string]any{"enabled": true}), 200, nil)
	if on, err := st.EnergyTracking(context.Background()); err != nil || !on {
		t.Fatal(on, err)
	}
	d := enrollAndConnect(t, ts, c, "New device", map[string]any{"actions": []string{}})
	d.send(t, "heartbeat", "", map[string]any{"cpu_usage_percent": 20})
	soon(t, "automatic estimate", func() bool {
		v, _ := getDevice(t, c, ts, d.deviceID)
		return v.Metrics != nil && v.Metrics.Power != nil && v.Metrics.Power.Kind == "estimate" && v.Metrics.Power.Uncertainty > 0
	})
}
