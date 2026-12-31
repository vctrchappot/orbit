package api

import (
	"errors"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/energy"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/store"
)

func (s *Server) registerEnergyRoutes() {
	handle := func(pattern string, role model.Role, fn http.HandlerFunc) {
		s.mux.Handle(pattern, s.requireAuth(role, fn))
	}
	handle("GET /api/v1/energy", model.RoleViewer, s.handleEnergy)
	handle("PUT /api/v1/energy/tracking", model.RoleAdmin, s.handleTracking)
	handle("PUT /api/v1/energy/tariffs", model.RoleAdmin, s.handleSetTariffs)
	handle("GET /api/v1/devices/{id}/energy", model.RoleViewer, s.handleDeviceEnergy)
	handle("PUT /api/v1/devices/{id}/energy", model.RoleAdmin, s.handleSetEnergy)
	handle("POST /api/v1/devices/{id}/energy/test", model.RoleAdmin, s.handleTestMeter)
}

// ---------- periods ----------

// energyBuckets returns the edges of the last hours, days, weeks or months in
// loc. The last bucket is the running one.
func energyBuckets(per string, now time.Time, loc *time.Location) []time.Time {
	now = now.In(loc)
	y, m, d := now.Date()
	edges := []time.Time{}
	switch per {
	case "hour":
		start := now.Truncate(time.Hour)
		for i := -23; i <= 1; i++ {
			edges = append(edges, start.Add(time.Duration(i)*time.Hour))
		}
	case "day":
		for i := -29; i <= 1; i++ {
			edges = append(edges, time.Date(y, m, d+i, 0, 0, 0, 0, loc))
		}
	case "week":
		monday := d - (int(now.Weekday())+6)%7
		for i := -11; i <= 1; i++ {
			edges = append(edges, time.Date(y, m, monday+7*i, 0, 0, 0, 0, loc))
		}
	case "month":
		for i := -11; i <= 1; i++ {
			edges = append(edges, time.Date(y, m+time.Month(i), 1, 0, 0, 0, 0, loc))
		}
	default:
		return nil
	}
	return edges
}

type pricedSlice struct {
	bucket int
	price  float64
}

// slicePrices cuts the buckets where the price changes. Before the first
// tariff its price applies too.
func slicePrices(edges []time.Time, tariffs []model.EnergyTariff, loc *time.Location) ([]model.EnergySlice, []pricedSlice) {
	slicesOut, priced := []model.EnergySlice{}, []pricedSlice{}
	starts := make([]time.Time, len(tariffs))
	for i, t := range tariffs {
		starts[i], _ = time.ParseInLocation(time.DateOnly, t.From, loc)
	}
	for b := 0; b+1 < len(edges); b++ {
		from, to := edges[b], edges[b+1]
		price := 0.0
		for i, t := range tariffs {
			if i == 0 || !starts[i].After(from) {
				price = t.CHFPerKWh
			}
		}
		for i, t := range tariffs {
			if i > 0 && starts[i].After(from) && starts[i].Before(to) {
				slicesOut, priced = append(slicesOut, model.EnergySlice{From: from, To: starts[i]}), append(priced, pricedSlice{b, price})
				from, price = starts[i], t.CHFPerKWh
			}
		}
		slicesOut, priced = append(slicesOut, model.EnergySlice{From: from, To: to}), append(priced, pricedSlice{b, price})
	}
	return slicesOut, priced
}

// ---------- answers ----------

type energyBucket struct {
	Uncertainty int       `json:"uncertainty_percent,omitempty"`
	Sources     []string  `json:"sources,omitempty"`
	Start       time.Time `json:"start"`
	Wh          float64   `json:"wh"`
	// EstimatedWh is the part of Wh that was calculated and not measured.
	EstimatedWh float64  `json:"estimated_wh"`
	PartsWh     float64  `json:"parts_wh"`
	Seconds     float64  `json:"seconds"`
	Cost        *float64 `json:"cost_chf,omitempty"`
}

// energyUse sums up one basis: whole devices, or parts of one.
type energyUse struct {
	Uncertainty int      `json:"uncertainty_percent,omitempty"`
	Wh          float64  `json:"wh"`
	Seconds     float64  `json:"seconds"`
	AvgWatts    *float64 `json:"avg_watts,omitempty"`
	MinWatts    *float64 `json:"min_watts,omitempty"`
	MaxWatts    *float64 `json:"max_watts,omitempty"`
}

func (u *energyUse) add(e model.EnergySum) {
	u.Uncertainty = max(u.Uncertainty, e.Uncertainty)
	u.Wh += e.WattSeconds / 3600
	u.Seconds += e.Seconds
	if u.MinWatts == nil || e.MinWatts < *u.MinWatts {
		u.MinWatts = &e.MinWatts
	}
	if u.MaxWatts == nil || e.MaxWatts > *u.MaxWatts {
		u.MaxWatts = &e.MaxWatts
	}
	if u.Seconds > 0 {
		avg := u.Wh * 3600 / u.Seconds
		u.AvgWatts = &avg
	}
}

type energyReport struct {
	Per     string         `json:"per"`
	From    time.Time      `json:"from"`
	To      time.Time      `json:"to"`
	Buckets []energyBucket `json:"buckets"`
	// Total covers whole devices only. Parts are never added to it.
	Total       energyUse             `json:"total"`
	EstimatedWh float64               `json:"estimated_wh"`
	Cost        *float64              `json:"cost_chf,omitempty"`
	Parts       energyUse             `json:"parts"`
	Kinds       map[string]*energyUse `json:"kinds"`
	// Basis of States: total, or parts when there is nothing else.
	Basis   string                `json:"basis"`
	States  map[string]*energyUse `json:"states"`
	Tariffs []model.EnergyTariff  `json:"tariffs"`
}

func newReport(per string, edges []time.Time, now time.Time, tariffs []model.EnergyTariff) *energyReport {
	r := &energyReport{Per: per, From: edges[0], To: now, Buckets: make([]energyBucket, len(edges)-1), Tariffs: tariffs,
		Kinds: map[string]*energyUse{}, States: map[string]*energyUse{}}
	for i := range r.Buckets {
		r.Buckets[i].Start = edges[i]
	}
	return r
}

func bump(m map[string]*energyUse, key string, e model.EnergySum) {
	if m[key] == nil {
		m[key] = &energyUse{}
	}
	m[key].add(e)
}

func (r *energyReport) fill(sums []model.EnergySum, priced []pricedSlice) {
	addCost := func(to **float64, chf float64) {
		if len(r.Tariffs) == 0 {
			return
		}
		if *to == nil {
			*to = new(float64)
		}
		**to += chf
	}
	addCost(&r.Cost, 0)
	r.Basis = "parts"
	for _, e := range sums {
		p := priced[e.Slice]
		b, wh := &r.Buckets[p.bucket], e.WattSeconds/3600
		bump(r.Kinds, e.Kind, e)
		if e.Kind == model.PowerParts {
			r.Parts.add(e)
			b.PartsWh += wh
			continue
		}
		r.Basis = "total"
		r.Total.add(e)
		b.Uncertainty = max(b.Uncertainty, e.Uncertainty)
		if !slices.Contains(b.Sources, e.Kind) {
			b.Sources = append(b.Sources, e.Kind)
		}
		b.Wh += wh
		b.Seconds += e.Seconds
		addCost(&b.Cost, wh/1000*p.price)
		addCost(&r.Cost, wh/1000*p.price)
		if e.Kind == model.PowerEstimate {
			r.EstimatedWh += wh
			b.EstimatedWh += wh
		}
	}
	for _, e := range sums {
		if (e.Kind == model.PowerParts) == (r.Basis == "parts") {
			bump(r.States, e.State, e)
		}
	}
}

type energyLive struct {
	Uncertainty int     `json:"uncertainty_percent"`
	Source      string  `json:"source"`
	Watts       float64 `json:"watts"`
	Kind        string  `json:"kind"`
}

func (s *Server) drawNow(id string) *energyLive {
	if l := s.energy.Now(id); l != nil {
		return &energyLive{l.Uncertainty, l.Source, l.Watts, l.Kind}
	}
	return nil
}

// energyQuery reads the period and the time zone, which decides where days begin.
func (s *Server) energyQuery(w http.ResponseWriter, r *http.Request) (string, []time.Time, *time.Location, bool) {
	per, zone := r.URL.Query().Get("per"), r.URL.Query().Get("tz")
	if per == "" {
		per = "day"
	}
	loc := time.Local
	if zone != "" {
		l, err := time.LoadLocation(zone)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_timezone", "tz must be a time zone such as Europe/Zurich")
			return "", nil, nil, false
		}
		loc = l
	}
	edges := energyBuckets(per, time.Now(), loc)
	if edges == nil {
		writeError(w, http.StatusBadRequest, "invalid_period", "per must be one of hour, day, week, month")
		return "", nil, nil, false
	}
	return per, edges, loc, true
}

func (s *Server) handleEnergy(w http.ResponseWriter, r *http.Request) {
	per, edges, loc, ok := s.energyQuery(w, r)
	if !ok {
		return
	}
	tariffs, err := s.store.EnergyTariffs(r.Context())
	parts, priced := slicePrices(edges, tariffs, loc)
	var sums []model.EnergySum
	if err == nil {
		sums, err = s.store.EnergySums(r.Context(), "", parts)
	}
	var devices []model.Device
	if err == nil {
		devices, err = s.store.ListDevices(r.Context())
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the energy data")
		return
	}
	now := time.Now().UTC()
	all := newReport(per, edges, now, tariffs)
	all.fill(sums, priced)

	type row struct {
		DeviceID    string      `json:"device_id"`
		Now         *energyLive `json:"now,omitempty"`
		Total       energyUse   `json:"total"`
		EstimatedWh float64     `json:"estimated_wh"`
		Cost        *float64    `json:"cost_chf,omitempty"`
		PartsWh     float64     `json:"parts_wh"`
	}
	byDevice := map[string][]model.EnergySum{}
	for _, e := range sums {
		byDevice[e.DeviceID] = append(byDevice[e.DeviceID], e)
	}
	rows := []row{}
	// The sum of the draw now counts whole devices only, like the energy.
	quality := 0
	watts, estimated, counted, real := 0.0, 0.0, 0, 0
	for _, d := range devices {
		if d.IsDemo {
			continue
		}
		real++
		rep := newReport(per, edges, now, tariffs)
		rep.fill(byDevice[d.ID], priced)
		one := row{DeviceID: d.ID, Now: s.drawNow(d.ID), Total: rep.Total, EstimatedWh: rep.EstimatedWh, Cost: rep.Cost, PartsWh: rep.Parts.Wh}
		if one.Now != nil && one.Now.Kind != model.PowerParts {
			quality = max(quality, one.Now.Uncertainty)
			watts += one.Now.Watts
			counted++
			if one.Now.Kind == model.PowerEstimate {
				estimated += one.Now.Watts
			}
		}
		rows = append(rows, one)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tracking": s.energy.Enabled(),
		"report":   all,
		"devices":  rows,
		"now":      map[string]any{"uncertainty_percent": quality, "watts": watts, "estimated_watts": estimated, "devices": counted, "of_devices": real},
	})
}

func (s *Server) energyDevice(w http.ResponseWriter, r *http.Request) (model.Device, bool) {
	dev, err := s.store.GetDevice(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Device not found")
		return dev, false
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load device")
		return dev, false
	}
	return dev, true
}

func (s *Server) handleDeviceEnergy(w http.ResponseWriter, r *http.Request) {
	per, edges, loc, ok := s.energyQuery(w, r)
	if !ok {
		return
	}
	dev, ok := s.energyDevice(w, r)
	if !ok {
		return
	}
	tariffs, err := s.store.EnergyTariffs(r.Context())
	parts, priced := slicePrices(edges, tariffs, loc)
	var sums []model.EnergySum
	if err == nil {
		sums, err = s.store.EnergySums(r.Context(), dev.ID, parts)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the energy data")
		return
	}
	rep := newReport(per, edges, time.Now().UTC(), tariffs)
	rep.fill(sums, priced)
	answer := map[string]any{"report": rep, "now": s.drawNow(dev.ID)}
	set := s.energy.Settings(dev.ID)
	if set.Meter != nil {
		answer["meter_kind"], answer["meter_error"] = set.Meter.Kind, s.energy.MeterError(dev.ID)
	}
	if userFromCtx(r).Role == model.RoleAdmin && actorTypeFromCtx(r) == "user" {
		answer["settings"] = set // with the address of the meter
	}
	writeJSON(w, http.StatusOK, answer)
}

// ---------- settings ----------

func (s *Server) handleSetTariffs(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Tariffs []model.EnergyTariff `json:"tariffs"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	bad := func(message string) { writeError(w, http.StatusBadRequest, "invalid_tariff", message) }
	if len(req.Tariffs) > 50 {
		bad("At most 50 prices are allowed")
		return
	}
	slices.SortFunc(req.Tariffs, func(a, b model.EnergyTariff) int { return strings.Compare(a.From, b.From) })
	for i, t := range req.Tariffs {
		if day, err := time.Parse(time.DateOnly, t.From); err != nil || day.Year() < 2000 || day.Year() > 2100 {
			bad("Each price needs the day it applies from")
			return
		}
		if math.IsNaN(t.CHFPerKWh) || t.CHFPerKWh < 0 || t.CHFPerKWh > 10 {
			bad("The price must be between 0 and 10 CHF per kWh")
			return
		}
		if i > 0 && req.Tariffs[i-1].From == t.From {
			bad("Two prices apply from the same day")
			return
		}
	}
	if err := s.store.SetEnergyTariffs(r.Context(), req.Tariffs); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the prices")
		return
	}
	s.auditEnergy(r, "energy.tariff_updated", nil, "energy_tariff", "", map[string]any{"prices": len(req.Tariffs)})
	writeJSON(w, http.StatusOK, map[string]any{"tariffs": req.Tariffs})
}

func (s *Server) auditEnergy(r *http.Request, action string, deviceID *string, kind, id string, details map[string]any) {
	u := userFromCtx(r)
	s.audit.Record(r.Context(), audit.Entry{ActorUserID: &u.ID, ActorEmail: u.Email, ActorType: actorTypeFromCtx(r), DeviceID: deviceID, Action: action,
		ResourceType: kind, ResourceID: id, Outcome: "success", IPAddress: audit.ClientIP(r), UserAgent: r.UserAgent(), Details: details})
}

type meterInput struct {
	model.EnergyMeter
	Token string `json:"token"`
}

// meter checks the input and picks the token. It answers itself on an error.
func (s *Server) meter(w http.ResponseWriter, deviceID string, in meterInput) (model.EnergyMeter, string, bool) {
	m, err := energy.CleanMeter(in.EnergyMeter)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_meter", err.Error())
		return m, "", false
	}
	if other := s.energy.SharedWith(deviceID, m); other != "" {
		writeError(w, http.StatusConflict, "meter_in_use", "Another device already uses this meter. Its energy would count twice.")
		return m, "", false
	}
	token := ""
	if m.Kind == energy.HomeAssistant {
		if token = s.energy.Token(deviceID, m, strings.TrimSpace(in.Token)); token == "" || len(token) > 1000 || strings.ContainsAny(token, "\r\n") {
			writeError(w, http.StatusBadRequest, "token_required", "Home Assistant needs a long-lived access token")
			return m, "", false
		}
	}
	return m, token, true
}

func (s *Server) handleTestMeter(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.energyDevice(w, r)
	if !ok {
		return
	}
	var in meterInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	m, token, ok := s.meter(w, dev.ID, in)
	if !ok {
		return
	}
	watts, err := energy.ReadMeter(r.Context(), m, token)
	if err != nil {
		writeError(w, http.StatusBadGateway, "meter_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"watts": watts})
}

func (s *Server) handleSetEnergy(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.energyDevice(w, r)
	if !ok {
		return
	}
	if dev.IsDemo {
		writeError(w, http.StatusConflict, "demo_device", "Demo devices use no energy")
		return
	}
	var req struct {
		IdleWatts *float64    `json:"idle_watts"`
		MaxWatts  *float64    `json:"max_watts"`
		Meter     *meterInput `json:"meter"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	set, token := model.EnergySettings{IdleWatts: req.IdleWatts, MaxWatts: req.MaxWatts}, ""
	if (set.IdleWatts == nil) != (set.MaxWatts == nil) || (set.IdleWatts != nil && (*set.IdleWatts <= 0 || *set.MaxWatts < *set.IdleWatts || *set.MaxWatts > 5000)) {
		writeError(w, http.StatusBadRequest, "invalid_estimate", "An estimate needs two values: when idle, and the higher one under full load")
		return
	}
	if req.Meter != nil {
		m, t, ok := s.meter(w, dev.ID, *req.Meter)
		if !ok {
			return
		}
		set.Meter, token = &m, t
	}
	if err := s.energy.Save(r.Context(), dev.ID, set, token); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the settings")
		return
	}
	details := map[string]any{"estimate": set.IdleWatts != nil}
	if set.Meter != nil {
		details["meter"] = set.Meter.Kind
	}
	s.auditEnergy(r, "energy.settings_updated", &dev.ID, "device", dev.ID, details)
	writeJSON(w, http.StatusOK, map[string]any{"settings": s.energy.Settings(dev.ID)})
}

func (s *Server) handleTracking(w http.ResponseWriter, r *http.Request) {
	if actorTypeFromCtx(r) != "user" {
		writeError(w, 403, "forbidden", "Browser session required")
		return
	}
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if decodeJSON(r, &req) != nil || req.Enabled == nil {
		writeError(w, 400, "invalid_body", "Give enabled as a boolean")
		return
	}
	if err := s.energy.Enable(r.Context(), *req.Enabled); err != nil {
		writeError(w, 500, "internal_error", "Could not save tracking")
		return
	}
	s.auditEnergy(r, "energy.tracking_updated", nil, "energy_tracking", "", map[string]any{"enabled": *req.Enabled})
	writeJSON(w, 200, req)
}
