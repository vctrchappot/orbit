package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/model"
)

var (
	ErrNotFound     = errors.New("not found")
	ErrConflict     = errors.New("conflict")
	ErrInvalidToken = errors.New("invalid, expired, or consumed token")
)

var slugInvalidRe = regexp.MustCompile(`[^a-z0-9]+`)

type Store struct {
	db *sql.DB
}

func New(db *sql.DB) *Store {
	return &Store{db: db}
}

func (s *Store) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(raw string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		t, _ = time.Parse(time.RFC3339, raw)
	}
	return t.UTC()
}

func parseNullTime(raw sql.NullString) *time.Time {
	if !raw.Valid || raw.String == "" {
		return nil
	}
	t := parseTime(raw.String)
	return &t
}

func Slugify(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = slugInvalidRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		return "device"
	}
	return s
}

// ---------- Users & Sessions ----------

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM users`).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

func (s *Store) CreateUser(ctx context.Context, email, name, passwordHash string, role model.Role) (model.User, error) {
	now := time.Now().UTC()
	u := model.User{
		ID:        auth.GenerateID("usr"),
		Email:     strings.ToLower(strings.TrimSpace(email)),
		Name:      strings.TrimSpace(name),
		Role:      role,
		CreatedAt: now,
		UpdatedAt: now,
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO users (id, email, name, password_hash, role, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, u.ID, u.Email, u.Name, passwordHash, string(u.Role), formatTime(now), formatTime(now))
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return model.User{}, ErrConflict
		}
		return model.User{}, err
	}
	return u, nil
}

func (s *Store) GetUserByEmail(ctx context.Context, email string) (model.User, string, error) {
	var u model.User
	var role, createdAt, updatedAt, hash, disabled string
	var lastLogin sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT id, email, name, password_hash, role, created_at, updated_at, last_login_at, disabled_at
		FROM users WHERE LOWER(email) = LOWER(?)
	`, strings.TrimSpace(email)).Scan(&u.ID, &u.Email, &u.Name, &hash, &role, &createdAt, &updatedAt, &lastLogin, &disabled)
	if errors.Is(err, sql.ErrNoRows) {
		return model.User{}, "", ErrNotFound
	}
	if err != nil {
		return model.User{}, "", err
	}
	u.Role = model.Role(role)
	u.CreatedAt = parseTime(createdAt)
	u.UpdatedAt = parseTime(updatedAt)
	u.LastLoginAt, u.Disabled = parseNullTime(lastLogin), disabled != ""
	return u, hash, nil
}

func (s *Store) ListUsers(ctx context.Context) ([]model.User, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, email, name, role, created_at, updated_at, last_login_at, disabled_at
		FROM users ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := []model.User{}
	for rows.Next() {
		var u model.User
		var role, createdAt, updatedAt, disabled string
		var lastLogin sql.NullString
		if err := rows.Scan(&u.ID, &u.Email, &u.Name, &role, &createdAt, &updatedAt, &lastLogin, &disabled); err != nil {
			return nil, err
		}
		u.Role = model.Role(role)
		u.CreatedAt = parseTime(createdAt)
		u.UpdatedAt = parseTime(updatedAt)
		u.LastLoginAt, u.Disabled = parseNullTime(lastLogin), disabled != ""
		users = append(users, u)
	}
	return users, rows.Err()
}

func (s *Store) TouchUserLogin(ctx context.Context, userID string) error {
	now := formatTime(time.Now().UTC())
	_, err := s.db.ExecContext(ctx, `UPDATE users SET last_login_at = ?, updated_at = ? WHERE id = ?`, now, now, userID)
	return err
}

func (s *Store) CreateSession(ctx context.Context, userID, tokenHash, ip, ua string, ttl time.Duration) error {
	now := time.Now().UTC()
	exp := now.Add(ttl)
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO sessions (id, user_id, token_hash, ip_address, user_agent, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, auth.GenerateID("ses"), userID, tokenHash, ip, ua, formatTime(exp), formatTime(now))
	return err
}

func (s *Store) GetSessionUser(ctx context.Context, tokenHash string) (model.User, error) {
	var u model.User
	var role, createdAt, updatedAt, expiresAt string
	var lastLogin sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT u.id, u.email, u.name, u.role, u.created_at, u.updated_at, u.last_login_at, s.expires_at
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND u.disabled_at = ''
	`, tokenHash).Scan(&u.ID, &u.Email, &u.Name, &role, &createdAt, &updatedAt, &lastLogin, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return model.User{}, ErrNotFound
	}
	if err != nil {
		return model.User{}, err
	}
	if time.Now().UTC().After(parseTime(expiresAt)) {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
		return model.User{}, ErrNotFound
	}
	u.Role = model.Role(role)
	u.CreatedAt = parseTime(createdAt)
	u.UpdatedAt = parseTime(updatedAt)
	u.LastLoginAt = parseNullTime(lastLogin)
	return u, nil
}

func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

func (s *Store) PruneExpiredSessions(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, formatTime(time.Now().UTC()))
	return err
}

// ---------- Devices ----------

type CreateDeviceInput struct {
	Name             string
	Kind             string
	Hostname         string
	OS               string
	OSVersion        string
	Arch             string
	CPUModel         string
	CPUCores         *int
	MemoryBytes      *int64
	GPUModel         string
	MACAddress       string
	BroadcastAddress string
	WolPort          int
	WolSupported     model.WolSupport
	WolNote          string
	TailscaleIP      string
	LANIP            string
	Notes            string
	IsDemo           bool
}

type UpdateDeviceInput struct {
	Name             *string
	Kind             *string
	Hostname         *string
	OS               *string
	CPUModel         *string
	MemoryBytes      *int64
	GPUModel         *string
	MACAddress       *string
	BroadcastAddress *string
	WolPort          *int
	WolSupported     *model.WolSupport
	WolNote          *string
	TailscaleIP      *string
	LANIP            *string
	Notes            *string
}

const deviceColumns = `
	id, name, slug, kind, hostname, os, os_version, arch, cpu_model, cpu_cores, memory_bytes,
	gpu_model, mac_address, broadcast_address, wol_port, wol_supported, wol_note,
	tailscale_ip, lan_ip, status, agent_version, agent_token_hash, agent_token_prefix,
	agent_enrolled_at, agent_revoked_at, capabilities_json, metrics_json, notes, is_demo,
	last_seen_at, last_metrics_at, created_at, updated_at, services_json, services_updated_at,
	COALESCE((SELECT group_name FROM device_labels l WHERE l.device_id = devices.id), ''),
	COALESCE((SELECT tags_json FROM device_labels l WHERE l.device_id = devices.id), '[]')
`

func scanDevice(scanner interface{ Scan(dest ...any) error }) (model.Device, error) {
	var d model.Device
	var cpuCores sql.NullInt64
	var memBytes sql.NullInt64
	var wolSupported, status string
	var agentHash, agentEnrolledAt, agentRevokedAt, lastSeenAt, lastMetricsAt sql.NullString
	var capsJSON, metricsJSON, servicesJSON string
	var servicesAt sql.NullString
	var isDemo int
	var createdAt, updatedAt, tagsJSON string

	err := scanner.Scan(
		&d.ID, &d.Name, &d.Slug, &d.Kind, &d.Hostname, &d.OS, &d.OSVersion, &d.Arch,
		&d.CPUModel, &cpuCores, &memBytes, &d.GPUModel, &d.MACAddress, &d.BroadcastAddress,
		&d.WolPort, &wolSupported, &d.WolNote, &d.TailscaleIP, &d.LANIP, &status,
		&d.AgentVersion, &agentHash, &d.AgentTokenPrefix, &agentEnrolledAt, &agentRevokedAt,
		&capsJSON, &metricsJSON, &d.Notes, &isDemo, &lastSeenAt, &lastMetricsAt,
		&createdAt, &updatedAt, &servicesJSON, &servicesAt,
		&d.Group, &tagsJSON,
	)
	if err != nil {
		return model.Device{}, err
	}
	if cpuCores.Valid {
		v := int(cpuCores.Int64)
		d.CPUCores = &v
	}
	if memBytes.Valid {
		v := memBytes.Int64
		d.MemoryBytes = &v
	}
	d.WolSupported = model.WolSupport(wolSupported)
	d.Status = model.DeviceStatus(status)
	d.AgentEnrolled = agentHash.Valid && agentHash.String != ""
	d.AgentEnrolledAt = parseNullTime(agentEnrolledAt)
	d.AgentRevokedAt = parseNullTime(agentRevokedAt)
	d.LastSeenAt = parseNullTime(lastSeenAt)
	d.LastMetricsAt = parseNullTime(lastMetricsAt)
	d.IsDemo = isDemo == 1
	d.CreatedAt = parseTime(createdAt)
	d.UpdatedAt = parseTime(updatedAt)

	if capsJSON != "" && capsJSON != "{}" {
		_ = json.Unmarshal([]byte(capsJSON), &d.Capabilities)
	}
	if d.Capabilities.Actions == nil {
		d.Capabilities.Actions = []string{}
	}
	if d.Capabilities.Metrics == nil {
		d.Capabilities.Metrics = []string{}
	}
	if metricsJSON != "" && metricsJSON != "{}" {
		var m model.DeviceMetrics
		if json.Unmarshal([]byte(metricsJSON), &m) == nil {
			d.Metrics = &m
		}
	}
	d.DetectedLANIP, d.DetectedTailscaleIP = model.DetectAddresses(d.Metrics)
	d.Services = []model.Service{}
	if servicesJSON != "" && servicesJSON != "[]" {
		_ = json.Unmarshal([]byte(servicesJSON), &d.Services)
	}
	d.ServicesUpdatedAt = parseNullTime(servicesAt)
	d.Tags = []string{}
	_ = json.Unmarshal([]byte(tagsJSON), &d.Tags)
	return d, nil
}

func (s *Store) ensureUniqueSlug(ctx context.Context, base string) (string, error) {
	slug := Slugify(base)
	for i := 0; i < 50; i++ {
		candidate := slug
		if i > 0 {
			candidate = fmt.Sprintf("%s-%d", slug, i+1)
		}
		var count int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM devices WHERE slug = ?`, candidate).Scan(&count); err != nil {
			return "", err
		}
		if count == 0 {
			return candidate, nil
		}
	}
	return auth.GenerateID("dev"), nil
}

func (s *Store) CreateDevice(ctx context.Context, in CreateDeviceInput) (model.Device, error) {
	now := time.Now().UTC()
	id := auth.GenerateID("dev")
	slug, err := s.ensureUniqueSlug(ctx, in.Name)
	if err != nil {
		return model.Device{}, err
	}
	kind := in.Kind
	if kind == "" {
		kind = "computer"
	}
	osName := in.OS
	if osName == "" {
		osName = "unknown"
	}
	wolPort := in.WolPort
	if wolPort == 0 {
		wolPort = 9
	}
	wolSupport := in.WolSupported
	if wolSupport == "" {
		wolSupport = model.WolUnknown
	}
	isDemo := 0
	if in.IsDemo {
		isDemo = 1
	}
	var cpuCores any
	if in.CPUCores != nil {
		cpuCores = *in.CPUCores
	}
	var memBytes any
	if in.MemoryBytes != nil {
		memBytes = *in.MemoryBytes
	}

	_, err = s.db.ExecContext(ctx, `
		INSERT INTO devices (
			id, name, slug, kind, hostname, os, os_version, arch, cpu_model, cpu_cores, memory_bytes,
			gpu_model, mac_address, broadcast_address, wol_port, wol_supported, wol_note,
			tailscale_ip, lan_ip, status, capabilities_json, metrics_json, notes, is_demo, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'unknown', '{}', '{}', ?, ?, ?, ?)
	`, id, strings.TrimSpace(in.Name), slug, kind, in.Hostname, osName, in.OSVersion, in.Arch,
		in.CPUModel, cpuCores, memBytes, in.GPUModel, strings.ToUpper(strings.TrimSpace(in.MACAddress)),
		strings.TrimSpace(in.BroadcastAddress), wolPort, string(wolSupport), in.WolNote,
		strings.TrimSpace(in.TailscaleIP), strings.TrimSpace(in.LANIP), in.Notes, isDemo,
		formatTime(now), formatTime(now),
	)
	if err != nil {
		return model.Device{}, err
	}
	return s.GetDevice(ctx, id)
}

func (s *Store) ListDevices(ctx context.Context) ([]model.Device, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+deviceColumns+` FROM devices ORDER BY is_demo ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Device{}
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) GetDevice(ctx context.Context, id string) (model.Device, error) {
	d, err := scanDevice(s.db.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM devices WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return model.Device{}, ErrNotFound
	}
	return d, err
}

func (s *Store) GetDeviceByAgentTokenHash(ctx context.Context, tokenHash string) (model.Device, error) {
	d, err := scanDevice(s.db.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM devices WHERE agent_token_hash = ?`, tokenHash))
	if errors.Is(err, sql.ErrNoRows) {
		return model.Device{}, ErrNotFound
	}
	return d, err
}

func (s *Store) UpdateDevice(ctx context.Context, id string, in UpdateDeviceInput) (model.Device, error) {
	cur, err := s.GetDevice(ctx, id)
	if err != nil {
		return model.Device{}, err
	}
	if in.Name != nil {
		cur.Name = strings.TrimSpace(*in.Name)
	}
	if in.Kind != nil {
		cur.Kind = *in.Kind
	}
	if in.Hostname != nil {
		cur.Hostname = strings.TrimSpace(*in.Hostname)
	}
	if in.OS != nil {
		cur.OS = strings.TrimSpace(*in.OS)
	}
	if in.CPUModel != nil {
		cur.CPUModel = strings.TrimSpace(*in.CPUModel)
	}
	if in.MemoryBytes != nil {
		cur.MemoryBytes = in.MemoryBytes
	}
	if in.GPUModel != nil {
		cur.GPUModel = strings.TrimSpace(*in.GPUModel)
	}
	macSource := ""
	if in.MACAddress != nil {
		mac := strings.ToUpper(strings.TrimSpace(*in.MACAddress))
		if mac != cur.MACAddress {
			macSource = "manual"
			if mac == "" {
				macSource = "auto"
			}
		}
		cur.MACAddress = mac
	}
	if in.BroadcastAddress != nil {
		cur.BroadcastAddress = strings.TrimSpace(*in.BroadcastAddress)
	}
	if in.WolPort != nil && *in.WolPort > 0 && *in.WolPort <= 65535 {
		cur.WolPort = *in.WolPort
	}
	if in.WolSupported != nil {
		cur.WolSupported = *in.WolSupported
	}
	if in.WolNote != nil {
		cur.WolNote = *in.WolNote
	}
	if in.TailscaleIP != nil {
		cur.TailscaleIP = strings.TrimSpace(*in.TailscaleIP)
	}
	if in.LANIP != nil {
		cur.LANIP = strings.TrimSpace(*in.LANIP)
	}
	if in.Notes != nil {
		cur.Notes = *in.Notes
	}

	var memBytes any
	if cur.MemoryBytes != nil {
		memBytes = *cur.MemoryBytes
	}
	_, err = s.db.ExecContext(ctx, `
		UPDATE devices SET
			name = ?, kind = ?, hostname = ?, os = ?, cpu_model = ?, memory_bytes = ?,
			gpu_model = ?, mac_address = ?, broadcast_address = ?, wol_port = ?,
			wol_supported = ?, wol_note = ?, tailscale_ip = ?, lan_ip = ?, notes = ?, updated_at = ?
		WHERE id = ?
	`, cur.Name, cur.Kind, cur.Hostname, cur.OS, cur.CPUModel, memBytes, cur.GPUModel,
		cur.MACAddress, cur.BroadcastAddress, cur.WolPort, string(cur.WolSupported),
		cur.WolNote, cur.TailscaleIP, cur.LANIP, cur.Notes, formatTime(time.Now().UTC()), id)
	if err != nil {
		return model.Device{}, err
	}
	if macSource != "" {
		if _, err := s.db.ExecContext(ctx, `UPDATE devices SET mac_source = ? WHERE id = ?`, macSource, id); err != nil {
			return model.Device{}, err
		}
	}
	return s.GetDevice(ctx, id)
}

func (s *Store) DeleteDevice(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM devices WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) SetDeviceStatus(ctx context.Context, id string, status model.DeviceStatus, touchLastSeen bool) error {
	now := formatTime(time.Now().UTC())
	if touchLastSeen {
		_, err := s.db.ExecContext(ctx, `UPDATE devices SET status = ?, last_seen_at = ?, updated_at = ? WHERE id = ?`, string(status), now, now, id)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE devices SET status = ?, updated_at = ? WHERE id = ?`, string(status), now, id)
	return err
}

func (s *Store) MarkStaleDevicesOffline(ctx context.Context, cutoff time.Time) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id FROM devices
		WHERE status = 'online' AND (last_seen_at IS NULL OR last_seen_at < ?)
	`, formatTime(cutoff))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	now := formatTime(time.Now().UTC())
	for _, id := range ids {
		_, _ = s.db.ExecContext(ctx, `UPDATE devices SET status = 'offline', updated_at = ? WHERE id = ?`, now, id)
	}
	return ids, nil
}

func (s *Store) ResetOnlineOnBoot(ctx context.Context) error {
	now := formatTime(time.Now().UTC())
	_, err := s.db.ExecContext(ctx, `UPDATE devices SET status = 'offline', updated_at = ? WHERE status = 'online'`, now)
	return err
}

func (s *Store) RecordHeartbeat(ctx context.Context, deviceID string, hb model.HeartbeatPayload) (model.Device, error) {
	now := time.Now().UTC()
	nowStr := formatTime(now)
	metrics := model.DeviceMetrics{
		AgentVersion:     hb.AgentVersion,
		Hostname:         hb.Hostname,
		OS:               hb.OS,
		OSVersion:        hb.OSVersion,
		Arch:             hb.Arch,
		UptimeSeconds:    hb.UptimeSeconds,
		BootTime:         hb.BootTime,
		CPUModel:         hb.CPUModel,
		CPUCores:         hb.CPUCores,
		CPUUsagePercent:  hb.CPUUsagePercent,
		LoadAvg1:         hb.LoadAvg1,
		LoadAvg5:         hb.LoadAvg5,
		LoadAvg15:        hb.LoadAvg15,
		MemoryTotalBytes: hb.MemoryTotalBytes,
		MemoryUsedBytes:  hb.MemoryUsedBytes,
		DiskTotalBytes:   hb.DiskTotalBytes,
		DiskUsedBytes:    hb.DiskUsedBytes,
		BatteryPercent:   hb.BatteryPercent,
		BatteryCharging:  hb.BatteryCharging,
		OnACPower:        hb.OnACPower,
		IPAddresses:      hb.IPAddresses,
		MACAddresses:     hb.MACAddresses,
		Interfaces:       SanitizeInterfaces(hb.Interfaces),
		GPUs:             SanitizeGPUs(hb.GPUs),
		Power:            hb.Draw,
		UserIdleSeconds:  hb.UserIdleSeconds,
	}
	if len(metrics.GPUs) == 0 {
		metrics.GPUs = nil
	}
	metricsJSON, _ := json.Marshal(metrics)
	capsJSON, _ := json.Marshal(hb.Capabilities)

	// Populate hardware identity if provided, preserving user-entered fields when empty.
	cur, err := s.GetDevice(ctx, deviceID)
	if err != nil {
		return model.Device{}, err
	}
	hostname := cur.Hostname
	if hb.Hostname != "" {
		hostname = hb.Hostname
	}
	osName := cur.OS
	if hb.OS != "" {
		osName = hb.OS
	}
	osVer := cur.OSVersion
	if hb.OSVersion != "" {
		osVer = hb.OSVersion
	}
	arch := cur.Arch
	if hb.Arch != "" {
		arch = hb.Arch
	}
	cpuModel := cur.CPUModel
	if hb.CPUModel != "" {
		cpuModel = hb.CPUModel
	}
	var cpuCores any
	if hb.CPUCores != nil {
		cpuCores = *hb.CPUCores
	} else if cur.CPUCores != nil {
		cpuCores = *cur.CPUCores
	}
	var memTotal any
	if hb.MemoryTotalBytes != nil {
		memTotal = *hb.MemoryTotalBytes
	} else if cur.MemoryBytes != nil {
		memTotal = *cur.MemoryBytes
	}

	_, err = s.db.ExecContext(ctx, `
		UPDATE devices SET
			hostname = ?, os = ?, os_version = ?, arch = ?, cpu_model = ?, cpu_cores = ?, memory_bytes = ?,
			agent_version = ?, capabilities_json = ?, metrics_json = ?, status = 'online',
			last_seen_at = ?, last_metrics_at = ?, updated_at = ?
		WHERE id = ?
	`, hostname, osName, osVer, arch, cpuModel, cpuCores, memTotal, hb.AgentVersion,
		string(capsJSON), string(metricsJSON), nowStr, nowStr, nowStr, deviceID)
	if err != nil {
		return model.Device{}, err
	}

	// Agents older than v0.3 send no services; leave stored state untouched then.
	if hb.Services != nil {
		svcJSON, _ := json.Marshal(SanitizeServices(hb.Services))
		if _, err := s.db.ExecContext(ctx, `UPDATE devices SET services_json = ?, services_updated_at = ? WHERE id = ?`,
			string(svcJSON), nowStr, deviceID); err != nil {
			return model.Device{}, err
		}
	}

	if id := validMachineID(hb.MachineID); id != "" {
		if _, err := s.db.ExecContext(ctx, `UPDATE devices SET machine_id = ? WHERE id = ? AND machine_id != ?`, id, deviceID, id); err != nil {
			return model.Device{}, err
		}
	}

	if err := s.refineWakeMAC(ctx, cur, hb.WakeMAC, metrics.Interfaces); err != nil {
		return model.Device{}, err
	}

	gpuUsage, gpuMem, gpuTemp := GPUAggregate(metrics.GPUs)
	var onAC any
	if hb.OnACPower != nil {
		if *hb.OnACPower {
			onAC = 1
		} else {
			onAC = 0
		}
	}
	_, _ = s.db.ExecContext(ctx, `
		INSERT INTO device_metrics (
			device_id, recorded_at, cpu_usage_percent, memory_used_bytes, memory_total_bytes,
			disk_used_bytes, disk_total_bytes, battery_percent, on_ac_power, uptime_seconds, load_avg_1,
			gpu_usage_percent, gpu_memory_used_bytes, gpu_temperature_c
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, deviceID, nowStr, hb.CPUUsagePercent, hb.MemoryUsedBytes, hb.MemoryTotalBytes,
		hb.DiskUsedBytes, hb.DiskTotalBytes, hb.BatteryPercent, onAC, hb.UptimeSeconds, hb.LoadAvg1,
		gpuUsage, gpuMem, gpuTemp)

	return s.GetDevice(ctx, deviceID)
}

func (s *Store) ListDeviceMetrics(ctx context.Context, deviceID string, limit int) ([]model.MetricPoint, error) {
	if limit <= 0 || limit > 200 {
		limit = 60
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT recorded_at, cpu_usage_percent, memory_used_bytes, memory_total_bytes,
		       disk_used_bytes, disk_total_bytes, battery_percent, on_ac_power, uptime_seconds, load_avg_1,
		       gpu_usage_percent, gpu_memory_used_bytes, gpu_temperature_c
		FROM device_metrics WHERE device_id = ?
		ORDER BY recorded_at DESC LIMIT ?
	`, deviceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	points := []model.MetricPoint{}
	for rows.Next() {
		var p model.MetricPoint
		var recAt string
		var cpu, batt, load, gpu, gtemp sql.NullFloat64
		var memU, memT, diskU, diskT, up, ac, gmem sql.NullInt64
		if err := rows.Scan(&recAt, &cpu, &memU, &memT, &diskU, &diskT, &batt, &ac, &up, &load, &gpu, &gmem, &gtemp); err != nil {
			return nil, err
		}
		if gpu.Valid {
			v := gpu.Float64
			p.GPUUsagePercent = &v
		}
		if gmem.Valid {
			v := gmem.Int64
			p.GPUMemoryUsedBytes = &v
		}
		if gtemp.Valid {
			v := gtemp.Float64
			p.GPUTemperatureC = &v
		}
		p.RecordedAt = parseTime(recAt)
		if cpu.Valid {
			v := cpu.Float64
			p.CPUUsagePercent = &v
		}
		if memU.Valid {
			v := memU.Int64
			p.MemoryUsedBytes = &v
		}
		if memT.Valid {
			v := memT.Int64
			p.MemoryTotalBytes = &v
		}
		if diskU.Valid {
			v := diskU.Int64
			p.DiskUsedBytes = &v
		}
		if diskT.Valid {
			v := diskT.Int64
			p.DiskTotalBytes = &v
		}
		if batt.Valid {
			v := batt.Float64
			p.BatteryPercent = &v
		}
		if ac.Valid {
			v := ac.Int64 == 1
			p.OnACPower = &v
		}
		if up.Valid {
			v := up.Int64
			p.UptimeSeconds = &v
		}
		if load.Valid {
			v := load.Float64
			p.LoadAvg1 = &v
		}
		points = append(points, p)
	}
	// Reverse into chronological order
	for i, j := 0, len(points)-1; i < j; i, j = i+1, j-1 {
		points[i], points[j] = points[j], points[i]
	}
	return points, rows.Err()
}

// ---------- Enrollment Tokens & Agent Auth ----------

func (s *Store) CreateEnrollmentToken(ctx context.Context, label string, deviceID *string, createdByUserID string, ttl time.Duration) (model.EnrollmentToken, string, error) {
	raw, hash, prefix, err := auth.GenerateToken("che_", 24)
	if err != nil {
		return model.EnrollmentToken{}, "", err
	}
	now := time.Now().UTC()
	tok := model.EnrollmentToken{
		ID:              auth.GenerateID("enr"),
		Label:           strings.TrimSpace(label),
		TokenPrefix:     prefix,
		DeviceID:        deviceID,
		CreatedByUserID: &createdByUserID,
		ExpiresAt:       now.Add(ttl),
		CreatedAt:       now,
	}
	if tok.Label == "" {
		tok.Label = "Agent enrollment"
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO enrollment_tokens (id, label, token_hash, token_prefix, device_id, created_by_user_id, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, tok.ID, tok.Label, hash, tok.TokenPrefix, tok.DeviceID, tok.CreatedByUserID, formatTime(tok.ExpiresAt), formatTime(now))
	if err != nil {
		return model.EnrollmentToken{}, "", err
	}
	return tok, raw, nil
}

func (s *Store) ListEnrollmentTokens(ctx context.Context) ([]model.EnrollmentToken, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, label, token_prefix, device_id, created_by_user_id, expires_at, used_at, used_by_device_id, revoked_at, created_at
		FROM enrollment_tokens ORDER BY created_at DESC LIMIT 100
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.EnrollmentToken{}
	for rows.Next() {
		var t model.EnrollmentToken
		var devID, creatorID, usedBy sql.NullString
		var expAt, createdAt string
		var usedAt, revokedAt sql.NullString
		if err := rows.Scan(&t.ID, &t.Label, &t.TokenPrefix, &devID, &creatorID, &expAt, &usedAt, &usedBy, &revokedAt, &createdAt); err != nil {
			return nil, err
		}
		if devID.Valid {
			v := devID.String
			t.DeviceID = &v
		}
		if creatorID.Valid {
			v := creatorID.String
			t.CreatedByUserID = &v
		}
		if usedBy.Valid {
			v := usedBy.String
			t.UsedByDeviceID = &v
		}
		t.ExpiresAt = parseTime(expAt)
		t.UsedAt = parseNullTime(usedAt)
		t.RevokedAt = parseNullTime(revokedAt)
		t.CreatedAt = parseTime(createdAt)
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) RevokeEnrollmentToken(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE enrollment_tokens SET revoked_at = ? WHERE id = ? AND used_at IS NULL AND revoked_at IS NULL
	`, formatTime(time.Now().UTC()), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// EnrollmentTokenUsable reports whether raw could still enroll a device.
func (s *Store) EnrollmentTokenUsable(ctx context.Context, raw string) (bool, error) {
	var expAt string
	err := s.db.QueryRowContext(ctx, `
		SELECT expires_at FROM enrollment_tokens WHERE token_hash = ? AND used_at IS NULL AND revoked_at IS NULL
	`, auth.HashToken(strings.TrimSpace(raw))).Scan(&expAt)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return time.Now().UTC().Before(parseTime(expAt)), nil
}

type EnrollAgentInput struct {
	MachineID       string
	EnrollmentToken string
	DeviceName      string
	Hostname        string
	OS              string
	OSVersion       string
	Arch            string
	CPUModel        string
	CPUCores        *int
	MemoryBytes     *int64
	MACAddress      string
	FormFactor      string
	AgentVersion    string
	Capabilities    model.DeviceCapabilities
}

// EnrollmentDefaults derives a new device's kind and honest Wake-on-LAN posture
// from what the agent reported. WoL is never marked "supported" at enrollment:
// it depends on firmware and NIC settings the agent cannot verify, so it stays
// "unknown"/"limited" until the operator confirms it with a real wake test.
func EnrollmentDefaults(osName, formFactor, deviceName string) (kind string, wol model.WolSupport, note string) {
	lowerName := strings.ToLower(deviceName)
	switch {
	case formFactor == "laptop":
		kind = "laptop"
	case formFactor == "desktop":
		kind = "desktop"
	case strings.Contains(lowerName, "macbook") || strings.Contains(lowerName, "laptop") || strings.Contains(lowerName, "zbook"):
		kind = "laptop"
	default:
		kind = "computer"
	}

	switch strings.ToLower(osName) {
	case "darwin":
		return kind, model.WolLimited, "Cold-boot WoL is unsupported over Wi-Fi on Apple Silicon MacBooks. Sleep wake may work with Power Nap or Ethernet dock."
	case "windows":
		if kind == "laptop" {
			return kind, model.WolLimited, "Laptop WoL usually needs wired Ethernet/dock and AC power; Wi-Fi and Modern Standby wake is rarely reliable. Verify with a real wake test."
		}
		return kind, model.WolUnknown, "Ethernet WoL needs BIOS/UEFI \"Wake on LAN\" (and ErP/deep sleep off) plus NIC \"Wake on Magic Packet\" in Device Manager. Verify with a real wake test."
	case "linux":
		if kind == "laptop" {
			return kind, model.WolLimited, "Laptop WoL usually needs wired Ethernet/dock and AC power. Enable with BIOS + `ethtool -s <nic> wol g`, then verify with a real wake test."
		}
		return kind, model.WolUnknown, "Ethernet WoL needs BIOS/UEFI wake support and `ethtool -s <nic> wol g` (persisted via NetworkManager/systemd-networkd). Verify with a real wake test."
	}
	return kind, model.WolUnknown, ""
}

// ConsumeEnrollmentAndIssueAgentToken validates and consumes the enrollment token atomically inside a transaction.
func (s *Store) ConsumeEnrollmentAndIssueAgentToken(ctx context.Context, in EnrollAgentInput) (model.Device, string, error) {
	tokenHash := auth.HashToken(strings.TrimSpace(in.EnrollmentToken))
	agentRaw, agentHash, agentPrefix, err := auth.GenerateToken("cha_", 32)
	if err != nil {
		return model.Device{}, "", err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.Device{}, "", err
	}
	defer func() { _ = tx.Rollback() }()

	var tokID string
	var boundDevID, usedAt, revokedAt sql.NullString
	var expAt string
	err = tx.QueryRowContext(ctx, `
		SELECT id, device_id, expires_at, used_at, revoked_at
		FROM enrollment_tokens WHERE token_hash = ?
	`, tokenHash).Scan(&tokID, &boundDevID, &expAt, &usedAt, &revokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Device{}, "", ErrInvalidToken
	}
	if err != nil {
		return model.Device{}, "", err
	}
	now := time.Now().UTC()
	if usedAt.Valid || revokedAt.Valid || now.After(parseTime(expAt)) {
		return model.Device{}, "", ErrInvalidToken
	}

	nowStr := formatTime(now)
	capsJSON, _ := json.Marshal(in.Capabilities)
	var deviceID string

	// The same machine enrolling again keeps its record, history and settings.
	machineID := validMachineID(in.MachineID)
	if (!boundDevID.Valid || boundDevID.String == "") && machineID != "" {
		var existing string
		err := tx.QueryRowContext(ctx, `SELECT id FROM devices WHERE machine_id = ? AND is_demo = 0 ORDER BY updated_at DESC LIMIT 1`, machineID).Scan(&existing)
		if err == nil {
			boundDevID = sql.NullString{String: existing, Valid: true}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return model.Device{}, "", err
		}
	}

	if boundDevID.Valid && boundDevID.String != "" {
		deviceID = boundDevID.String
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM devices WHERE id = ?`, deviceID).Scan(&exists); err != nil {
			return model.Device{}, "", err
		}
		if exists == 0 {
			return model.Device{}, "", ErrNotFound
		}
		var cpuCores any
		if in.CPUCores != nil {
			cpuCores = *in.CPUCores
		}
		var memBytes any
		if in.MemoryBytes != nil {
			memBytes = *in.MemoryBytes
		}
		_, err = tx.ExecContext(ctx, `
			UPDATE devices SET
				hostname = CASE WHEN ? != '' THEN ? ELSE hostname END,
				os = CASE WHEN ? != '' THEN ? ELSE os END,
				os_version = CASE WHEN ? != '' THEN ? ELSE os_version END,
				arch = CASE WHEN ? != '' THEN ? ELSE arch END,
				cpu_model = CASE WHEN ? != '' THEN ? ELSE cpu_model END,
				cpu_cores = COALESCE(?, cpu_cores),
				memory_bytes = COALESCE(?, memory_bytes),
				mac_address = CASE WHEN mac_address = '' AND ? != '' THEN ? ELSE mac_address END,
				agent_version = ?, agent_token_hash = ?, agent_token_prefix = ?,
				agent_enrolled_at = ?, agent_revoked_at = NULL, capabilities_json = ?,
				is_demo = 0, updated_at = ?
			WHERE id = ?
		`, in.Hostname, in.Hostname, in.OS, in.OS, in.OSVersion, in.OSVersion, in.Arch, in.Arch,
			in.CPUModel, in.CPUModel, cpuCores, memBytes, strings.ToUpper(in.MACAddress), strings.ToUpper(in.MACAddress),
			in.AgentVersion, agentHash, agentPrefix, nowStr, string(capsJSON), nowStr, deviceID)
		if err != nil {
			return model.Device{}, "", err
		}
	} else {
		deviceID = auth.GenerateID("dev")
		name := strings.TrimSpace(in.DeviceName)
		if name == "" {
			name = strings.TrimSpace(in.Hostname)
		}
		if name == "" {
			name = "Enrolled Device"
		}
		slug := Slugify(name)
		// Ensure uniqueness inside transaction
		finalSlug := slug
		for i := 1; i < 50; i++ {
			var c int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM devices WHERE slug = ?`, finalSlug).Scan(&c); err != nil {
				return model.Device{}, "", err
			}
			if c == 0 {
				break
			}
			finalSlug = fmt.Sprintf("%s-%d", slug, i+1)
		}
		kind, wolSupport, wolNote := EnrollmentDefaults(in.OS, in.FormFactor, name)
		var cpuCores any
		if in.CPUCores != nil {
			cpuCores = *in.CPUCores
		}
		var memBytes any
		if in.MemoryBytes != nil {
			memBytes = *in.MemoryBytes
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO devices (
				id, name, slug, kind, hostname, os, os_version, arch, cpu_model, cpu_cores, memory_bytes,
				mac_address, wol_port, wol_supported, wol_note, status, agent_version, agent_token_hash,
				agent_token_prefix, agent_enrolled_at, capabilities_json, metrics_json, is_demo, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 9, ?, ?, 'offline', ?, ?, ?, ?, ?, '{}', 0, ?, ?)
		`, deviceID, name, finalSlug, kind, in.Hostname, in.OS, in.OSVersion, in.Arch, in.CPUModel, cpuCores, memBytes,
			strings.ToUpper(in.MACAddress), string(wolSupport), wolNote, in.AgentVersion, agentHash, agentPrefix,
			nowStr, string(capsJSON), nowStr, nowStr)
		if err != nil {
			return model.Device{}, "", err
		}
	}

	if machineID != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE devices SET machine_id = ? WHERE id = ?`, machineID, deviceID); err != nil {
			return model.Device{}, "", err
		}
	}

	_, err = tx.ExecContext(ctx, `
		UPDATE enrollment_tokens SET used_at = ?, used_by_device_id = ? WHERE id = ?
	`, nowStr, deviceID, tokID)
	if err != nil {
		return model.Device{}, "", err
	}

	if err := tx.Commit(); err != nil {
		return model.Device{}, "", err
	}
	dev, err := s.GetDevice(ctx, deviceID)
	return dev, agentRaw, err
}

func (s *Store) RevokeDeviceAgent(ctx context.Context, deviceID string) (model.Device, error) {
	now := formatTime(time.Now().UTC())
	res, err := s.db.ExecContext(ctx, `
		UPDATE devices SET
			agent_token_hash = NULL, agent_token_prefix = '', agent_revoked_at = ?,
			status = 'offline', updated_at = ?
		WHERE id = ?
	`, now, now, deviceID)
	if err != nil {
		return model.Device{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return model.Device{}, ErrNotFound
	}
	return s.GetDevice(ctx, deviceID)
}

// ---------- Wake Requests ----------

func (s *Store) CreateWakeRequest(ctx context.Context, req model.WakeRequest) (model.WakeRequest, error) {
	if req.ID == "" {
		req.ID = auth.GenerateID("wol")
	}
	if req.SentAt.IsZero() {
		req.SentAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO wake_requests (id, device_id, requested_by_user_id, requested_by_email, mac_address, broadcast_address, port, status, error_message, sent_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, req.ID, req.DeviceID, req.RequestedByUserID, req.RequestedByEmail, req.MACAddress,
		req.BroadcastAddress, req.Port, req.Status, req.ErrorMessage, formatTime(req.SentAt))
	return req, err
}

func (s *Store) ResolvePendingWakeRequests(ctx context.Context, deviceID string) ([]model.WakeRequest, error) {
	now := time.Now().UTC()
	cutoff := now.Add(-15 * time.Minute)
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, device_id, requested_by_user_id, requested_by_email, mac_address, broadcast_address, port, status, error_message, sent_at, reconnected_at
		FROM wake_requests WHERE device_id = ? AND status = 'sent' AND sent_at >= ?
	`, deviceID, formatTime(cutoff))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var resolved []model.WakeRequest
	for rows.Next() {
		var w model.WakeRequest
		var uid sql.NullString
		var sentAt string
		var recAt sql.NullString
		if err := rows.Scan(&w.ID, &w.DeviceID, &uid, &w.RequestedByEmail, &w.MACAddress, &w.BroadcastAddress, &w.Port, &w.Status, &w.ErrorMessage, &sentAt, &recAt); err != nil {
			return nil, err
		}
		if uid.Valid {
			v := uid.String
			w.RequestedByUserID = &v
		}
		w.SentAt = parseTime(sentAt)
		w.Status = "reconnected"
		t := now
		w.ReconnectedAt = &t
		resolved = append(resolved, w)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, w := range resolved {
		_, _ = s.db.ExecContext(ctx, `UPDATE wake_requests SET status = 'reconnected', reconnected_at = ? WHERE id = ?`, formatTime(now), w.ID)
	}
	return resolved, nil
}

func (s *Store) ListWakeRequests(ctx context.Context, deviceID string, limit int) ([]model.WakeRequest, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	var rows *sql.Rows
	var err error
	if deviceID != "" {
		rows, err = s.db.QueryContext(ctx, `
			SELECT id, device_id, requested_by_user_id, requested_by_email, mac_address, broadcast_address, port, status, error_message, sent_at, reconnected_at
			FROM wake_requests WHERE device_id = ? ORDER BY sent_at DESC LIMIT ?
		`, deviceID, limit)
	} else {
		rows, err = s.db.QueryContext(ctx, `
			SELECT id, device_id, requested_by_user_id, requested_by_email, mac_address, broadcast_address, port, status, error_message, sent_at, reconnected_at
			FROM wake_requests ORDER BY sent_at DESC LIMIT ?
		`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.WakeRequest{}
	for rows.Next() {
		var w model.WakeRequest
		var uid, recAt sql.NullString
		var sentAt string
		if err := rows.Scan(&w.ID, &w.DeviceID, &uid, &w.RequestedByEmail, &w.MACAddress, &w.BroadcastAddress, &w.Port, &w.Status, &w.ErrorMessage, &sentAt, &recAt); err != nil {
			return nil, err
		}
		if uid.Valid {
			v := uid.String
			w.RequestedByUserID = &v
		}
		w.SentAt = parseTime(sentAt)
		w.ReconnectedAt = parseNullTime(recAt)
		out = append(out, w)
	}
	return out, rows.Err()
}

// ---------- Device Actions ----------

func (s *Store) CreateDeviceAction(ctx context.Context, a model.DeviceAction) (model.DeviceAction, error) {
	if a.ID == "" {
		a.ID = auth.GenerateID("act")
	}
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	if len(a.Params) == 0 {
		a.Params = json.RawMessage("{}")
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO device_actions (id, device_id, action_type, requested_by_user_id, requested_by_email, params_json, status, message, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, a.ID, a.DeviceID, a.ActionType, a.RequestedByUserID, a.RequestedByEmail, string(a.Params), a.Status, a.Message, formatTime(a.CreatedAt))
	return a, err
}

func (s *Store) CompleteDeviceAction(ctx context.Context, id, status, message string, durationMs *int64) (model.DeviceAction, error) {
	now := time.Now().UTC()
	var dur any
	if durationMs != nil {
		dur = *durationMs
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE device_actions SET status = ?, message = ?, duration_ms = ?, completed_at = ? WHERE id = ?
	`, status, message, dur, formatTime(now), id)
	if err != nil {
		return model.DeviceAction{}, err
	}
	return s.GetDeviceAction(ctx, id)
}

func (s *Store) GetDeviceAction(ctx context.Context, id string) (model.DeviceAction, error) {
	var a model.DeviceAction
	var uid, compAt sql.NullString
	var dur sql.NullInt64
	var params, createdAt string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, device_id, action_type, requested_by_user_id, requested_by_email, params_json, status, message, duration_ms, created_at, completed_at
		FROM device_actions WHERE id = ?
	`, id).Scan(&a.ID, &a.DeviceID, &a.ActionType, &uid, &a.RequestedByEmail, &params, &a.Status, &a.Message, &dur, &createdAt, &compAt)
	if errors.Is(err, sql.ErrNoRows) {
		return model.DeviceAction{}, ErrNotFound
	}
	if err != nil {
		return model.DeviceAction{}, err
	}
	if uid.Valid {
		v := uid.String
		a.RequestedByUserID = &v
	}
	if dur.Valid {
		v := dur.Int64
		a.DurationMs = &v
	}
	a.Params = json.RawMessage(params)
	a.CreatedAt = parseTime(createdAt)
	a.CompletedAt = parseNullTime(compAt)
	return a, nil
}

func (s *Store) ListDeviceActions(ctx context.Context, deviceID string, limit int) ([]model.DeviceAction, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	var rows *sql.Rows
	var err error
	if deviceID != "" {
		rows, err = s.db.QueryContext(ctx, `
			SELECT id, device_id, action_type, requested_by_user_id, requested_by_email, params_json, status, message, duration_ms, created_at, completed_at
			FROM device_actions WHERE device_id = ? ORDER BY created_at DESC LIMIT ?
		`, deviceID, limit)
	} else {
		rows, err = s.db.QueryContext(ctx, `
			SELECT id, device_id, action_type, requested_by_user_id, requested_by_email, params_json, status, message, duration_ms, created_at, completed_at
			FROM device_actions ORDER BY created_at DESC LIMIT ?
		`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.DeviceAction{}
	for rows.Next() {
		var a model.DeviceAction
		var uid, compAt sql.NullString
		var dur sql.NullInt64
		var params, createdAt string
		if err := rows.Scan(&a.ID, &a.DeviceID, &a.ActionType, &uid, &a.RequestedByEmail, &params, &a.Status, &a.Message, &dur, &createdAt, &compAt); err != nil {
			return nil, err
		}
		if uid.Valid {
			v := uid.String
			a.RequestedByUserID = &v
		}
		if dur.Valid {
			v := dur.Int64
			a.DurationMs = &v
		}
		a.Params = json.RawMessage(params)
		a.CreatedAt = parseTime(createdAt)
		a.CompletedAt = parseNullTime(compAt)
		out = append(out, a)
	}
	return out, rows.Err()
}

// ---------- Audit Logs ----------

func (s *Store) InsertAuditLog(ctx context.Context, entry audit.Entry) (model.AuditLog, error) {
	now := time.Now().UTC()
	details := audit.MarshalDetails(entry.Details)
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO audit_logs (
			actor_user_id, actor_email, actor_type, device_id, action,
			resource_type, resource_id, outcome, ip_address, user_agent, details_json, created_at, service_account_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
			COALESCE(NULLIF(?, ''), (SELECT service_account_id FROM workloads WHERE ? = 'workload' AND id = ?)))
	`, entry.ActorUserID, entry.ActorEmail, entry.ActorType, entry.DeviceID, entry.Action,
		entry.ResourceType, entry.ResourceID, entry.Outcome, entry.IPAddress, entry.UserAgent,
		string(details), formatTime(now), entry.ServiceAccountID, entry.ResourceType, entry.ResourceID)
	if err != nil {
		return model.AuditLog{}, err
	}
	id, _ := res.LastInsertId()
	return model.AuditLog{
		ID:           id,
		ActorUserID:  entry.ActorUserID,
		ActorEmail:   entry.ActorEmail,
		ActorType:    entry.ActorType,
		DeviceID:     entry.DeviceID,
		Action:       entry.Action,
		ResourceType: entry.ResourceType,
		ResourceID:   entry.ResourceID,
		Outcome:      entry.Outcome,
		IPAddress:    entry.IPAddress,
		UserAgent:    entry.UserAgent,
		Details:      details,
		CreatedAt:    now,
	}, nil
}

func (s *Store) ListAuditLogs(ctx context.Context, deviceID, action string, limit int) ([]model.AuditLog, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	clauses := []string{}
	args := []any{}
	if deviceID != "" {
		clauses = append(clauses, "device_id = ?")
		args = append(args, deviceID)
	}
	if action != "" {
		clauses = append(clauses, "action LIKE ?")
		args = append(args, "%"+action+"%")
	}
	query := `
		SELECT id, actor_user_id, actor_email, actor_type, device_id, action,
		       resource_type, resource_id, outcome, ip_address, user_agent, details_json, created_at
		FROM audit_logs
	`
	if len(clauses) > 0 {
		query += " WHERE " + strings.Join(clauses, " AND ")
	}
	query += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.AuditLog{}
	for rows.Next() {
		var a model.AuditLog
		var uid, devID sql.NullString
		var details, createdAt string
		if err := rows.Scan(&a.ID, &uid, &a.ActorEmail, &a.ActorType, &devID, &a.Action,
			&a.ResourceType, &a.ResourceID, &a.Outcome, &a.IPAddress, &a.UserAgent, &details, &createdAt); err != nil {
			return nil, err
		}
		if uid.Valid {
			v := uid.String
			a.ActorUserID = &v
		}
		if devID.Valid {
			v := devID.String
			a.DeviceID = &v
		}
		a.Details = json.RawMessage(details)
		a.CreatedAt = parseTime(createdAt)
		out = append(out, a)
	}
	return out, rows.Err()
}

// ---------- Explicit Demo Seed ----------

func (s *Store) SeedDemoDevices(ctx context.Context) (int, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM devices`).Scan(&count); err != nil {
		return 0, err
	}
	if count > 0 {
		return 0, nil
	}
	gb := func(n int64) *int64 { v := n * 1024 * 1024 * 1024; return &v }
	cores := func(n int) *int { return &n }

	seeds := []CreateDeviceInput{
		{
			Name:         "MacBook Pro M4 Pro",
			Kind:         "laptop",
			Hostname:     "macbook-pro-m4.local",
			OS:           "darwin",
			Arch:         "arm64",
			CPUModel:     "Apple M4 Pro",
			CPUCores:     cores(14),
			MemoryBytes:  gb(24),
			GPUModel:     "Apple M4 Pro Integrated GPU",
			WolSupported: model.WolLimited,
			WolNote:      "Demo entry. Cold-boot WoL is unsupported over Wi-Fi on Apple Silicon MacBooks. Enroll your real MacBook agent to replace this entry.",
			Notes:        "Demo seed record representing your primary MacBook Pro. Replace or bind via agent enrollment.",
			IsDemo:       true,
		},
		{
			Name:         "Windows Desktop (7600X)",
			Kind:         "desktop",
			Hostname:     "desktop-7600x",
			OS:           "windows",
			Arch:         "amd64",
			CPUModel:     "AMD Ryzen 5 7600X",
			CPUCores:     cores(6),
			MemoryBytes:  gb(32),
			GPUModel:     "AMD Radeon RX 9070 XT",
			WolSupported: model.WolSupported,
			WolNote:      "Demo entry. Supports Ethernet Wake-on-LAN once MAC address, BIOS wake settings, and Windows NIC properties are configured.",
			Notes:        "Demo seed record. Enroll the real desktop with scripts/install-agent-windows.ps1 to replace it.",
			IsDemo:       true,
		},
		{
			Name:         "Windows Desktop (5700X3D)",
			Kind:         "desktop",
			Hostname:     "desktop-5700x3d",
			OS:           "windows",
			Arch:         "amd64",
			CPUModel:     "AMD Ryzen 7 5700X3D",
			CPUCores:     cores(8),
			MemoryBytes:  gb(32),
			GPUModel:     "NVIDIA GeForce RTX 5060",
			WolSupported: model.WolSupported,
			WolNote:      "Demo entry. Supports Ethernet Wake-on-LAN once MAC address and BIOS settings are configured.",
			Notes:        "Demo seed record. Enroll the real desktop with scripts/install-agent-windows.ps1; NVML GPU telemetry is planned for v0.3.",
			IsDemo:       true,
		},
		{
			Name:         "HP ZBook Ultra G1a",
			Kind:         "laptop",
			Hostname:     "hp-zbook-ultra",
			OS:           "windows",
			Arch:         "amd64",
			CPUModel:     "AMD Ryzen AI Max",
			GPUModel:     "Radeon Integrated",
			WolSupported: model.WolLimited,
			WolNote:      "Demo entry. WoL is dock/Ethernet-dependent on laptops.",
			Notes:        "Demo seed record. Enroll the real laptop with scripts/install-agent-windows.ps1 (or install-agent-linux.sh) to replace it.",
			IsDemo:       true,
		},
	}

	created := 0
	for _, seed := range seeds {
		if _, err := s.CreateDevice(ctx, seed); err != nil {
			return created, err
		}
		created++
	}
	return created, nil
}
