package energy

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/model"
)

func p(v float64) *float64 { return &v }

type booking struct {
	kind, state string
	seconds, wh float64
}

func (f *fakeStore) EnergyTracking(context.Context) (bool, error)  { return false, nil }
func (f *fakeStore) SetEnergyTracking(context.Context, bool) error { return nil }
func (f *fakeStore) Calibration(context.Context, string) (model.Calibration, error) {
	return model.Calibration{}, nil
}
func (f *fakeStore) SaveCalibration(context.Context, string, model.Calibration) error { return nil }

type fakeStore struct {
	booked   []booking
	settings map[string]model.EnergySettings
	workflow bool
}

func (f *fakeStore) AddEnergy(_ context.Context, _, kind, state string, from, to time.Time, watts float64, uncertainty int) error {
	f.booked = append(f.booked, booking{kind, state, to.Sub(from).Seconds(), watts * to.Sub(from).Hours()})
	return nil
}
func (f *fakeStore) EnergySettings(context.Context) (map[string]model.EnergySettings, error) {
	if f.settings == nil {
		f.settings = map[string]model.EnergySettings{}
	}
	return f.settings, nil
}
func (f *fakeStore) SetEnergySettings(context.Context, string, model.EnergySettings) error {
	return nil
}
func (f *fakeStore) WorkflowRunningOn(context.Context, string) (bool, error) { return f.workflow, nil }

func bench(t *testing.T) (*Tracker, *fakeStore, *time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	st := &fakeStore{}
	tr := New(st, t.TempDir(), 45*time.Second, slog.New(slog.NewTextHandler(io.Discard, nil)))
	tr.now = func() time.Time { return now }
	if err := tr.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	return tr, st, &now
}

func beat(watts *float64, cpu float64) model.HeartbeatPayload {
	return model.HeartbeatPayload{CPUUsagePercent: &cpu, Power: &model.PowerReading{SystemWatts: watts, SystemSource: "battery", Note: "no_sensor"}}
}

func TestDrawNeverMixesKinds(t *testing.T) {
	gpu := []model.GPU{{Name: "RTX", PowerWatts: p(120)}}
	guess := model.EnergySettings{IdleWatts: p(40), MaxWatts: p(240)}
	for name, tc := range map[string]struct {
		hb    model.HeartbeatPayload
		set   model.EnergySettings
		watts float64
		kind  string
		note  string
		parts int
	}{
		"old agent":            {model.HeartbeatPayload{}, model.EnergySettings{}, 0, "", "agent_old", 0},
		"nothing to read":      {beat(nil, 5), model.EnergySettings{}, 0, "", "no_sensor", 0},
		"sensor of the device": {model.HeartbeatPayload{CPUUsagePercent: p(50), GPUs: gpu, Power: &model.PowerReading{SystemWatts: p(31)}}, guess, 31, model.PowerSystem, "", 1},
		"estimate":             {model.HeartbeatPayload{CPUUsagePercent: p(25), GPUs: gpu, Power: &model.PowerReading{Note: "on_mains"}}, guess, 90, model.PowerEstimate, "on_mains", 1},
		"no load, no estimate": {model.HeartbeatPayload{Power: &model.PowerReading{}}, guess, 0, "", "no_sensor", 0},
		"parts":                {model.HeartbeatPayload{GPUs: gpu, Power: &model.PowerReading{CPUWatts: p(30)}}, model.EnergySettings{}, 150, model.PowerParts, "no_sensor", 2},
		"chip counts the processor already": {model.HeartbeatPayload{GPUs: []model.GPU{{Name: "890M", PowerWatts: p(22), PowerIncludesCPU: true}},
			Power: &model.PowerReading{CPUWatts: p(18)}}, model.EnergySettings{}, 22, model.PowerParts, "no_sensor", 1},
		"nonsense": {model.HeartbeatPayload{Power: &model.PowerReading{SystemWatts: p(1e9), CPUWatts: p(-3)}}, model.EnergySettings{}, 0, "", "no_sensor", 0},
	} {
		d := Draw(tc.hb, tc.set)
		if (d.Watts == nil) != (tc.kind == "") || (d.Watts != nil && *d.Watts != tc.watts) || d.Kind != tc.kind || d.Note != tc.note || len(d.Parts) != tc.parts {
			t.Errorf("%s: %+v", name, d)
		}
	}
}

func TestGapsStayEmpty(t *testing.T) {
	tr, st, now := bench(t)
	ctx := context.Background()
	step := func(d time.Duration, watts *float64, cpu float64) {
		*now = now.Add(d)
		tr.Heartbeat(ctx, "a", beat(watts, cpu))
	}
	step(0, p(10), 2)
	step(15*time.Second, p(20), 2)
	step(15*time.Second, p(60), 80)
	step(10*time.Minute, p(60), 80) // asleep
	st.workflow = true
	step(15*time.Second, p(60), 1)
	want := []booking{{"system", "idle", 15, 15 * 15.0 / 3600}, {"system", "load", 15, 40 * 15.0 / 3600}, {"system", "job", 15, 60 * 15.0 / 3600}}
	if len(st.booked) != len(want) {
		t.Fatalf("%+v", st.booked)
	}
	for i, b := range st.booked {
		if b.kind != want[i].kind || b.state != want[i].state || b.seconds != want[i].seconds || math.Abs(b.wh-want[i].wh) > 1e-9 {
			t.Errorf("%d: %+v", i, b)
		}
	}
	if tr.Now("a") == nil {
		t.Fatal("a fresh sample is the draw now")
	}
	*now = now.Add(time.Hour)
	if tr.Now("a") != nil {
		t.Fatal("an old sample is not the draw now")
	}
}

func TestMeterCountsOnceAndWhileOff(t *testing.T) {
	tr, st, now := bench(t)
	ctx := context.Background()
	m := model.EnergyMeter{Kind: Tasmota, Address: "http://192.168.1.9"}
	if err := tr.Save(ctx, "a", model.EnergySettings{Meter: &m}, ""); err != nil {
		t.Fatal(err)
	}
	watts, fail := 80.0, error(nil)
	tr.read = func(context.Context, model.EnergyMeter, string) (float64, error) { return watts, fail }
	tr.poll(ctx)
	*now = now.Add(5 * time.Second)
	if d := tr.Heartbeat(ctx, "a", beat(p(50), 90)); *d.Watts != 80 || d.Kind != model.PowerWall {
		t.Fatalf("the meter knows better: %+v", d)
	}
	if len(st.booked) != 0 {
		t.Fatal("the heartbeat booked energy that the meter books", st.booked)
	}
	*now = now.Add(10 * time.Second)
	tr.poll(ctx)
	watts = 2
	for range 4 { // the device is shut down
		*now = now.Add(15 * time.Second)
		tr.poll(ctx)
	}
	if first, last := st.booked[0], st.booked[len(st.booked)-1]; first.state != "load" || first.kind != "wall" || last.state != "off" || last.seconds != 15 {
		t.Fatalf("%+v", st.booked)
	}
	fail = errors.New("no answer")
	tr.poll(ctx)
	n := len(st.booked)
	*now = now.Add(90 * time.Second)
	if d := tr.Heartbeat(ctx, "a", beat(p(50), 90)); d.Kind != model.PowerSystem || tr.MeterError("a") != "no answer" || len(st.booked) != n+1 {
		t.Fatalf("without the meter the device's own sensor takes over: %+v %+v", d, st.booked[n:])
	}
}

func TestTokensStayInTheirFile(t *testing.T) {
	tr, st, _ := bench(t)
	ctx := context.Background()
	m := model.EnergyMeter{Kind: HomeAssistant, Address: "http://192.168.1.5:8123", Entity: "sensor.a"}
	if err := tr.Save(ctx, "a", model.EnergySettings{Meter: &m}, "secret"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(tr.secret)
	if err != nil || (os.PathSeparator == '/' && info.Mode().Perm() != 0o600) {
		t.Fatal(info, err)
	}
	if got := tr.Settings("a"); !got.Meter.HasToken {
		t.Fatal("the dashboard must know that there is a token")
	}
	elsewhere := m
	elsewhere.Address = "http://192.168.1.66:8123"
	if tr.Token("a", m, "") != "secret" || tr.Token("a", elsewhere, "") != "" || tr.Token("b", m, "") != "" {
		t.Fatal("a stored token must only go where it was meant for")
	}
	if tr.SharedWith("b", m) != "a" || tr.SharedWith("a", m) != "" {
		t.Fatal("one meter belongs to one device")
	}
	again := New(st, filepath.Dir(tr.secret), time.Minute, tr.logger)
	if err := again.Load(ctx); err != nil || again.tokens["a"] != "secret" {
		t.Fatal("the token is lost after a restart", err)
	}
	tr.Forget("a")
	if _, err := os.Stat(tr.secret); !os.IsNotExist(err) {
		t.Fatal("the token of a deleted device is still there")
	}
}

func TestMeterAddresses(t *testing.T) {
	good := map[string]model.EnergyMeter{
		"http://192.168.1.40":             {Kind: Shelly, Address: " 192.168.1.40/ "},
		"http://homeassistant.local:8123": {Kind: HomeAssistant, Address: "HomeAssistant.local:8123", Entity: "sensor.desk_power"},
		"http://100.100.1.2":              {Kind: MyStrom, Address: "http://100.100.1.2"},
	}
	for want, in := range good {
		if m, err := CleanMeter(in); err != nil || m.Address != want {
			t.Errorf("%+v: %+v %v", in, m, err)
		}
	}
	for _, in := range []model.EnergyMeter{
		{Kind: Shelly, Address: "8.8.8.8"}, {Kind: Shelly, Address: "169.254.169.254"}, {Kind: Shelly, Address: "192.168.1.4/admin"},
		{Kind: Shelly, Address: "http://user:pw@192.168.1.4"}, {Kind: Shelly, Address: "192.168.1.4?x=1"}, {Kind: Shelly, Address: "file:///etc/passwd"}, {Kind: Shelly, Address: ""},
		{Kind: Shelly, Address: "192.168.1.4", Entity: "0&x=1"}, {Kind: HomeAssistant, Address: "192.168.1.4", Entity: "../config"}, {Kind: "other", Address: "192.168.1.4"},
	} {
		if m, err := CleanMeter(in); err == nil {
			t.Errorf("accepted %+v as %+v", in, m)
		}
	}
	// A name that points out of the network is stopped when connecting.
	if err := get(context.Background(), "http://1.1.1.1/", "", &struct{}{}); !errors.Is(err, errNotLocal) {
		t.Fatal(err)
	}
}

func TestReadMeters(t *testing.T) {
	answers := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/states/sensor.desk" && r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if a, ok := answers[r.URL.RequestURI()]; ok {
			_, _ = io.WriteString(w, a)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	for name, tc := range map[string]struct {
		kind, entity, token string
		answers             map[string]string
		watts               float64
		fails               bool
	}{
		"shelly gen 1":            {Shelly, "0", "", map[string]string{"/shelly": `{"type":"SHPLG-S"}`, "/meter/0": `{"power":41.5,"is_valid":true}`}, 41.5, false},
		"shelly gen 2":            {Shelly, "0", "", map[string]string{"/shelly": `{"gen":2}`, "/rpc/Switch.GetStatus?id=0": `{"id":0,"apower":18.2,"aenergy":{"total":5}}`}, 18.2, false},
		"shelly without relay":    {Shelly, "0", "", map[string]string{"/shelly": `{"gen":3}`, "/rpc/PM1.GetStatus?id=0": `{"apower":7}`}, 7, false},
		"shelly without a meter":  {Shelly, "0", "", map[string]string{"/shelly": `{"gen":2}`, "/rpc/Switch.GetStatus?id=0": `{"output":true}`}, 0, true},
		"tasmota":                 {Tasmota, "", "", map[string]string{"/cm?cmnd=Status%208": `{"StatusSNS":{"ENERGY":{"Total":3.1,"Power":63}}}`}, 63, false},
		"tasmota without a meter": {Tasmota, "", "", map[string]string{"/cm?cmnd=Status%208": `{"StatusSNS":{"Time":"x"}}`}, 0, true},
		"mystrom, all off":        {MyStrom, "", "", map[string]string{"/report": `{"power":0,"relay":true}`}, 0, false},
		"home assistant":          {HomeAssistant, "sensor.desk", "tok", map[string]string{"/api/states/sensor.desk": `{"state":"0.12","attributes":{"unit_of_measurement":"kW"}}`}, 120, false},
		"wrong token":             {HomeAssistant, "sensor.desk", "bad", nil, 0, true},
		"wrong sensor":            {HomeAssistant, "sensor.desk", "tok", map[string]string{"/api/states/sensor.desk": `{"state":"21","attributes":{"unit_of_measurement":"°C"}}`}, 0, true},
		"sensor offline":          {HomeAssistant, "sensor.desk", "tok", map[string]string{"/api/states/sensor.desk": `{"state":"unavailable","attributes":{"unit_of_measurement":"W"}}`}, 0, true},
		"nonsense":                {MyStrom, "", "", map[string]string{"/report": `{"power":-40}`}, 0, true},
		"not a meter":             {MyStrom, "", "", map[string]string{"/report": `<html>`}, 0, true},
	} {
		answers = tc.answers
		w, err := ReadMeter(context.Background(), model.EnergyMeter{Kind: tc.kind, Address: srv.URL, Entity: tc.entity}, tc.token)
		if (err != nil) != tc.fails || math.Abs(w-tc.watts) > 1e-9 {
			t.Errorf("%s: %v W, %v", name, w, err)
		}
	}
}

func TestAutomatic(t *testing.T) {
	tr, _, now := bench(t)
	ctx := context.Background()
	if err := tr.Enable(ctx, true); err != nil {
		t.Fatal(err)
	}
	h := beat(nil, 50)
	a := tr.Heartbeat(ctx, "a", h)
	if a.Kind != "estimate" || a.Uncertainty != 60 {
		t.Fatal(a)
	}
	h.Power.CPUWatts = p(20)
	h.GPUs = []model.GPU{{PowerWatts: p(40), PowerIncludesCPU: true}}
	b := tr.Heartbeat(ctx, "a", h)
	if b.Source != "components" || math.Abs(*b.Watts-60) > .01 {
		t.Fatal(*b.Watts, b)
	}
	h.Power.SystemWatts = p(54)
	c := tr.Heartbeat(ctx, "a", h)
	if c.Kind != "system" || *c.Watts != 60 {
		t.Fatal(c)
	}
	d, _ := tr.device("a")
	if d.cal.Battery == 0 || d.cal.Gain != 0 {
		t.Fatal(d.cal)
	}
	m := model.EnergyMeter{Kind: Shelly, Address: "http://127.0.0.1"}
	if err := tr.Save(ctx, "a", model.EnergySettings{Meter: &m}, ""); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Second)
	tr.meterSample(ctx, "a", m, 80, nil)
	if v := tr.Heartbeat(ctx, "a", h); v.Kind != "wall" || *v.Watts != 80 || v.Uncertainty != 5 {
		t.Fatal(v)
	}
}

func TestUniqueCorrelation(t *testing.T) {
	var h []observation
	for i := range 30 {
		x := float64(i * i % 37)
		h = append(h, observation{watts: 2*x + 8, loads: map[string]float64{"a": x, "b": 4}})
	}
	if match(h) != "a" {
		t.Fatal("missed unique match")
	}
	for _, s := range h {
		s.loads["b"] = s.loads["a"]
	}
	if match(h) != "" {
		t.Fatal("ambiguous match")
	}
}

type nutStream struct {
	io.Reader
	io.Writer
}

func TestNUTReadOnly(t *testing.T) {
	var requests strings.Builder
	input := strings.NewReader("BEGIN LIST UPS\nUPS desk \"Office\"\nUPS bad;command \"Ignore\"\nUPS rack \"Rack\"\nEND LIST UPS\nVAR desk ups.realpower \"41.2\"\nVAR rack ups.load \"99\"\n")
	values, err := queryUPS(nutStream{input, &requests}, "127.0.0.1")
	if err != nil || len(values) != 1 || values[model.EnergyMeter{Kind: nut, Address: "127.0.0.1", Entity: "desk"}] != 41.2 {
		t.Fatal(values, err)
	}
	if requests.String() != "LIST UPS\nGET VAR desk ups.realpower\nGET VAR rack ups.realpower\n" {
		t.Fatal(requests.String())
	}
}

func TestAutomaticMeterAmbiguity(t *testing.T) {
	tr, _, now := bench(t)
	ctx := context.Background()
	if err := tr.Enable(ctx, true); err != nil {
		t.Fatal(err)
	}
	history := map[model.EnergyMeter][]observation{}
	a, b := model.EnergyMeter{Kind: Shelly}, model.EnergyMeter{Kind: MyStrom}
	for i := range 30 {
		*now = now.Add(pollEvery)
		load := float64(i * i % 79)
		tr.Heartbeat(ctx, "a", beat(nil, load))
		tr.associate(ctx, history, map[model.EnergyMeter]float64{a: load + 10, b: load + 12})
	}
	d, _ := tr.device("a")
	if d.auto != nil {
		t.Fatal("two equivalent outlets")
	}
}

func TestCalibrationLeavesComponentsIntact(t *testing.T) {
	tr, _, _ := bench(t)
	ctx := context.Background()
	if err := tr.Enable(ctx, true); err != nil {
		t.Fatal(err)
	}
	d, _ := tr.device("gpu")
	d.loaded = true
	d.cal.Gain = .25
	h := beat(nil, 5)
	h.GPUs = []model.GPU{{PowerWatts: p(180)}}
	v := tr.Heartbeat(ctx, "gpu", h)
	if v.Kind != "estimate" || v.Watts == nil || *v.Watts <= 200 {
		t.Fatalf("lost measured GPU power: %+v", v)
	}
}

func TestLoadFitAndLid(t *testing.T) {
	var fit model.EnergyFit
	idle, busy := [6]float64{1}, [6]float64{1, 1}
	for range 200 {
		learn(&fit, idle, .7, 1)
		learn(&fit, busy, 1.4, 1)
	}
	if math.Abs(predict(&fit, idle)-.7) > .02 || math.Abs(predict(&fit, busy)-1.4) > .02 {
		t.Fatal(fit)
	}
	closed := true
	h := beat(nil, 10)
	h.Power.Chassis = "laptop"
	open, _, _ := estimate(h, nil)
	h.Power.LidClosed = &closed
	shut, _, _ := estimate(h, nil)
	if math.Abs(open-shut-3/.9) > .01 {
		t.Fatal(open, shut)
	}
}
