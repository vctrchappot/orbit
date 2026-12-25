package api

// SSH keys: Orbit knows public keys only and keeps them in a block of its own in
// the authorized_keys of the account the agent runs as.

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/security"
	"github.com/vctr/compute-hub/services/core/internal/sessions"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"golang.org/x/crypto/ssh"
)

type sshSigner = ssh.Signer

// tailnet are the addresses of Tailscale devices. New keys work only from there
// unless somebody decides otherwise.
var tailnet = []string{"100.64.0.0/10", "fd7a:115c:a1e0::/48"}

const (
	maxKeyLabel = 60
	keyRetry    = 5 * time.Minute
	keysOffHint = "Not allowed on this device. Allow it there with: compute-hub-agent configure --allow-ssh-keys, then restart the agent."
)

// keyGrant is one line that a device should have.
type keyGrant struct {
	ID        string     `json:"id"`
	PublicKey string     `json:"public_key"`
	Label     string     `json:"label"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	From      []string   `json:"from,omitempty"`
	Probe     bool       `json:"probe,omitempty"`
}

// keyPlan is what the keys of one device should become.
type keyPlan struct {
	grants   []keyGrant
	active   []string // keys that are on the device once it confirmed
	removing []string
}

// planKeys decides which keys belong on a device now. An old key stays until
// its replacement is confirmed there.
func planKeys(keys []model.SSHKey, deviceID string, now time.Time) (plan keyPlan, involved bool) {
	on := func(k model.SSHKey) string {
		for _, d := range k.Devices {
			if d.DeviceID == deviceID {
				return d.State
			}
		}
		return ""
	}
	state := map[string]string{}
	for _, k := range keys {
		state[k.ID] = on(k)
	}
	for _, k := range keys {
		st := state[k.ID]
		if st == "" || st == "removed" {
			continue
		}
		involved = true
		expired := k.ExpiresAt != nil && !k.ExpiresAt.After(now)
		replaced := k.ReplacedBy != "" && state[k.ReplacedBy] == "active"
		if st == "removing" || k.RevokedAt != nil || expired || replaced {
			plan.removing = append(plan.removing, k.ID)
			continue
		}
		plan.grants = append(plan.grants, keyGrant{ID: k.ID, PublicKey: k.PublicKey, Label: k.Label, ExpiresAt: k.ExpiresAt, From: k.From})
		plan.active = append(plan.active, k.ID)
	}
	return plan, involved
}

// syncDeviceKeys brings the keys on a connected device up to date. Without
// force it does nothing when the device already confirmed this list.
func (s *Server) syncDeviceKeys(ctx context.Context, dev model.Device, force bool) error {
	lock := s.security.lock(dev.ID)
	lock.Lock()
	defer lock.Unlock()
	keys, err := s.store.SSHKeys(ctx)
	if err != nil {
		return err
	}
	plan, involved := planKeys(keys, dev.ID, time.Now())
	st := s.security
	st.mu.Lock()
	probe, probing := st.probes[dev.ID]
	last, retry := st.synced[dev.ID], st.retryAt[dev.ID]
	st.mu.Unlock()
	if probing {
		plan.grants = append(plan.grants, probe)
	}
	if !involved && !probing && !force {
		return nil
	}
	raw, _ := json.Marshal([]any{plan.grants, plan.removing})
	want := string(raw)
	if !force && (want == last || time.Now().Before(retry)) {
		return nil
	}
	fail := func(err error) error {
		for _, id := range plan.active {
			_ = s.store.NoteSSHKeyProblem(ctx, id, dev.ID, err.Error())
		}
		for _, id := range plan.removing {
			_ = s.store.NoteSSHKeyProblem(ctx, id, dev.ID, err.Error())
		}
		st.mu.Lock()
		st.retryAt[dev.ID] = time.Now().Add(keyRetry)
		st.mu.Unlock()
		s.hub.Broadcast("security.updated", map[string]string{"part": "keys"})
		return err
	}
	// Taking away all keys works even after the permission was withdrawn.
	if !dev.Capabilities.SSHKeys && len(plan.grants) > 0 {
		return fail(errors.New(keysOffHint))
	}
	if plan.grants == nil {
		plan.grants = []keyGrant{}
	}
	var answer struct {
		Keys []security.Key `json:"keys"`
	}
	if err := s.ask(ctx, dev.ID, "ssh_keys", map[string]any{"grants": plan.grants}, 20*time.Second, &answer); err != nil {
		return fail(err)
	}
	has := func(id string) bool {
		i := slices.IndexFunc(keys, func(k model.SSHKey) bool { return k.ID == id })
		return i >= 0 && slices.ContainsFunc(answer.Keys, func(k security.Key) bool { return k.Managed && k.Fingerprint == keys[i].Fingerprint })
	}
	for _, id := range plan.active {
		if !has(id) {
			return fail(errors.New("the device did not take over the key"))
		}
		if err := s.store.SetSSHKeyDevice(ctx, id, dev.ID, "active", ""); err != nil {
			return err
		}
	}
	for _, id := range plan.removing {
		if err := s.store.SetSSHKeyDevice(ctx, id, dev.ID, "removed", ""); err != nil {
			return err
		}
	}
	st.mu.Lock()
	st.synced[dev.ID] = want
	delete(st.retryAt, dev.ID)
	st.mu.Unlock()
	if len(plan.active)+len(plan.removing) > 0 {
		s.retireReplaced(ctx)
		s.hub.Broadcast("security.updated", map[string]string{"part": "keys"})
	}
	return nil
}

// retireReplaced revokes a key once its replacement took over everywhere.
func (s *Server) retireReplaced(ctx context.Context) {
	keys, err := s.store.SSHKeys(ctx)
	if err != nil {
		return
	}
	for _, k := range keys {
		if k.ReplacedBy == "" || k.RevokedAt != nil {
			continue
		}
		if !slices.ContainsFunc(k.Devices, func(d model.SSHKeyDevice) bool { return d.State != "removed" }) {
			_ = s.store.RevokeSSHKey(ctx, k.ID)
		}
	}
}

// syncSoon updates devices without making the person wait for them.
func (s *Server) syncSoon(ctx context.Context, deviceIDs []string) {
	ctx = context.WithoutCancel(ctx)
	for _, id := range deviceIDs {
		dev, err := s.store.GetDevice(ctx, id)
		if err != nil || !s.hub.IsAgentConnected(id) {
			continue
		}
		s.security.mu.Lock()
		delete(s.security.retryAt, id)
		s.security.mu.Unlock()
		go func() {
			ctx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			// Twice: a rotation first adds the new key and then drops the old one.
			if s.syncDeviceKeys(ctx, dev, false) == nil {
				_ = s.syncDeviceKeys(ctx, dev, false)
			}
			if dev.Capabilities.Security {
				_, _ = s.scan(ctx, dev)
			}
		}()
	}
}

// trySSH signs in and leaves again.
func trySSH(ctx context.Context, host string, port int, user string, signer sshSigner) error {
	ip, err := sessions.ValidatePrivateHost(host)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	addr := net.JoinHostPort(ip.String(), strconv.Itoa(port))
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("port %d does not answer", port)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{
		User: user, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		// The key exists for this one test and nothing is sent afterwards, so
		// a wrong host learns nothing.
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		return fmt.Errorf("signing in on port %d failed", port)
	}
	return ssh.NewClient(c, chans, reqs).Close()
}

// ---------- endpoints ----------

func (s *Server) handleListKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.store.SSHKeys(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the keys")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys, "default_from": tailnet})
}

// parseKey accepts one public key without options.
func parseKey(line string) (model.SSHKey, error) {
	var k model.SSHKey
	line = strings.TrimSpace(line)
	if strings.Contains(line, "PRIVATE KEY") {
		return k, errors.New("this is a private key. It must stay with you; paste the public one, the file that ends in .pub")
	}
	if line == "" || len(line) > 8192 || strings.ContainsAny(line, "\r\n") {
		return k, errors.New("paste one public key, a single line")
	}
	pub, comment, options, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil || len(options) > 0 {
		return k, errors.New("this is not an SSH public key")
	}
	switch pub.Type() {
	case ssh.KeyAlgoED25519, ssh.KeyAlgoSKED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521, ssh.KeyAlgoSKECDSA256:
	case ssh.KeyAlgoRSA:
		c, _ := pub.(ssh.CryptoPublicKey)
		if key, ok := c.CryptoPublicKey().(*rsa.PublicKey); !ok || key.N.BitLen() < 3072 {
			return k, errors.New("RSA keys need at least 3072 bits. An Ed25519 key is shorter and safer")
		}
	default:
		return k, errors.New("keys of the type " + pub.Type() + " are no longer safe")
	}
	k.Type, k.Fingerprint, k.Label = pub.Type(), ssh.FingerprintSHA256(pub), comment
	k.PublicKey = pub.Type() + " " + base64.StdEncoding.EncodeToString(pub.Marshal())
	return k, nil
}

func cleanLabel(label string) (string, error) {
	label = strings.Join(strings.Fields(label), " ")
	if label == "" || len(label) > maxKeyLabel || strings.ContainsFunc(label, func(r rune) bool { return r < ' ' || r == '"' || r == '#' }) {
		return "", fmt.Errorf("give the key a name of at most %d characters without quotes or #", maxKeyLabel)
	}
	return label, nil
}

func checkFrom(from []string) error {
	if len(from) > 10 {
		return errors.New("at most 10 networks are allowed")
	}
	for _, f := range from {
		if p, err := netip.ParsePrefix(f); err != nil || p != p.Masked() {
			return fmt.Errorf("%q is not a network such as 192.168.1.0/24", f)
		}
	}
	return nil
}

func checkExpiry(t *time.Time) error {
	if t != nil && !t.After(time.Now()) {
		return errors.New("the end date is in the past")
	}
	return nil
}

func (s *Server) handleCreateKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Label     string     `json:"label"`
		PublicKey string     `json:"public_key"`
		From      *[]string  `json:"from"`
		ExpiresAt *time.Time `json:"expires_at"`
		DeviceIDs []string   `json:"device_ids"`
		Password  string     `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	key, err := parseKey(req.PublicKey)
	if err == nil && strings.TrimSpace(req.Label) != "" {
		key.Label = req.Label
	}
	if err == nil {
		key.Label, err = cleanLabel(key.Label)
	}
	key.From, key.ExpiresAt = tailnet, req.ExpiresAt
	if req.From != nil {
		key.From = *req.From
	}
	if err = errors.Join(err, checkFrom(key.From), checkExpiry(key.ExpiresAt)); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_key", strings.ReplaceAll(err.Error(), "\n", "; "))
		return
	}
	if !s.keyDevices(w, r, req.DeviceIDs) || !s.confirmPassword(w, r, req.Password) {
		return
	}
	s.addKey(w, r, key, req.DeviceIDs, "ssh_key.created", nil)
}

// keyDevices checks that every device exists and may be managed.
func (s *Server) keyDevices(w http.ResponseWriter, r *http.Request, ids []string) bool {
	for _, id := range ids {
		if dev, err := s.store.GetDevice(r.Context(), id); err != nil || dev.IsDemo {
			writeError(w, http.StatusNotFound, "not_found", "Device not found")
			return false
		}
		if !s.allowed(w, r, userFromCtx(r), id, model.PermSecurity) {
			return false
		}
	}
	return true
}

func (s *Server) addKey(w http.ResponseWriter, r *http.Request, key model.SSHKey, deviceIDs []string, action string, replaces *model.SSHKey) {
	ctx := r.Context()
	key.ID, key.CreatedBy = auth.GenerateID("key"), userFromCtx(r).Email
	err := s.store.CreateSSHKey(ctx, key)
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, "key_exists", "Orbit already knows this key")
		return
	}
	for _, id := range deviceIDs {
		if err == nil {
			err = s.store.SetSSHKeyDevice(ctx, key.ID, id, "pending", "")
		}
	}
	details := map[string]any{"label": key.Label, "fingerprint": key.Fingerprint, "devices": deviceIDs, "from": key.From}
	if err == nil && replaces != nil {
		details["replaces"] = replaces.Fingerprint
		err = s.store.ReplaceSSHKey(ctx, replaces.ID, key.ID)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the key")
		return
	}
	s.auditSecurity(r, "", action, "ssh_key", key.ID, details)
	s.syncSoon(ctx, deviceIDs)
	s.keyAnswer(w, r, key.ID, http.StatusCreated)
}

func (s *Server) keyAnswer(w http.ResponseWriter, r *http.Request, id string, status int) {
	key, err := s.store.SSHKey(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the key")
		return
	}
	s.hub.Broadcast("security.updated", map[string]string{"part": "keys"})
	writeJSON(w, status, map[string]any{"key": key})
}

func (s *Server) loadKey(w http.ResponseWriter, r *http.Request) (model.SSHKey, bool) {
	key, err := s.store.SSHKey(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "Key not found")
		return key, false
	}
	return key, true
}

func (s *Server) usableKey(w http.ResponseWriter, r *http.Request) (model.SSHKey, bool) {
	key, ok := s.loadKey(w, r)
	if ok && (key.RevokedAt != nil || key.ReplacedBy != "") {
		writeError(w, http.StatusConflict, "key_revoked", "This key was revoked or replaced")
		return key, false
	}
	return key, ok
}

func (s *Server) handleUpdateKey(w http.ResponseWriter, r *http.Request) {
	key, ok := s.usableKey(w, r)
	if !ok {
		return
	}
	var req struct {
		Label     *string         `json:"label"`
		From      *[]string       `json:"from"`
		ExpiresAt json.RawMessage `json:"expires_at"` // null removes it
		DeviceIDs *[]string       `json:"device_ids"`
		Password  string          `json:"password"`
		// AcceptLockout confirms taking the last key off a device.
		AcceptLockout bool `json:"accept_lockout"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	var err error
	if req.Label != nil {
		key.Label, err = cleanLabel(*req.Label)
	}
	if req.From != nil {
		key.From = *req.From
		err = errors.Join(err, checkFrom(key.From))
	}
	if req.ExpiresAt != nil {
		key.ExpiresAt = nil
		if json.Unmarshal(req.ExpiresAt, &key.ExpiresAt) != nil {
			err = errors.Join(err, errors.New("the end date is not valid"))
		}
		err = errors.Join(err, checkExpiry(key.ExpiresAt))
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_key", strings.ReplaceAll(err.Error(), "\n", "; "))
		return
	}
	touched, add, drop := []string{}, []string{}, []string{}
	for _, d := range key.Devices {
		if d.State != "removed" {
			touched = append(touched, d.DeviceID)
		}
	}
	if req.DeviceIDs != nil {
		for _, id := range *req.DeviceIDs {
			if !slices.ContainsFunc(key.Devices, func(d model.SSHKeyDevice) bool {
				return d.DeviceID == id && d.State != "removed" && d.State != "removing"
			}) {
				add = append(add, id)
			}
		}
		for _, d := range key.Devices {
			if !slices.Contains(*req.DeviceIDs, d.DeviceID) && d.State != "removed" {
				drop = append(drop, d.DeviceID)
			}
		}
	}
	// Changing networks or the end date reaches every device that has the key.
	affects := slices.Concat(add, drop)
	if req.From != nil || req.ExpiresAt != nil {
		affects = append(affects, touched...)
	}
	if !s.keyDevices(w, r, affects) {
		return
	}
	if names := s.lastKeyOn(r.Context(), key, drop); len(names) > 0 && !req.AcceptLockout {
		writeError(w, http.StatusConflict, "last_key", lockoutMessage(names))
		return
	}
	// Only taking a key away goes without the password.
	if (len(add) > 0 || req.From != nil || req.ExpiresAt != nil) && !s.confirmPassword(w, r, req.Password) {
		return
	}
	err = s.store.UpdateSSHKey(r.Context(), key)
	for _, id := range add {
		err = errors.Join(err, s.store.SetSSHKeyDevice(r.Context(), key.ID, id, "pending", ""))
	}
	for _, id := range drop {
		err = errors.Join(err, s.store.SetSSHKeyDevice(r.Context(), key.ID, id, "removing", ""))
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the key")
		return
	}
	s.auditSecurity(r, "", "ssh_key.updated", "ssh_key", key.ID, map[string]any{"label": key.Label, "added": add, "removed": drop, "from": key.From, "expires_at": key.ExpiresAt})
	s.syncSoon(r.Context(), slices.Concat(touched, add))
	s.keyAnswer(w, r, key.ID, http.StatusOK)
}

// handleRotateKey replaces a key. Each device drops the old one only after it
// confirmed the new one, so there is no moment without a key.
func (s *Server) handleRotateKey(w http.ResponseWriter, r *http.Request) {
	old, ok := s.usableKey(w, r)
	if !ok {
		return
	}
	var req struct {
		PublicKey string     `json:"public_key"`
		ExpiresAt *time.Time `json:"expires_at"`
		Password  string     `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	key, err := parseKey(req.PublicKey)
	if err = errors.Join(err, checkExpiry(req.ExpiresAt)); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_key", strings.ReplaceAll(err.Error(), "\n", "; "))
		return
	}
	key.Label, key.From, key.ExpiresAt = old.Label, old.From, req.ExpiresAt
	devices := []string{}
	for _, d := range old.Devices {
		if d.State == "active" || d.State == "pending" {
			devices = append(devices, d.DeviceID)
		}
	}
	if !s.keyDevices(w, r, devices) || !s.confirmPassword(w, r, req.Password) {
		return
	}
	s.addKey(w, r, key, devices, "ssh_key.rotated", &old)
}

func (s *Server) handleRevokeKey(w http.ResponseWriter, r *http.Request) {
	key, ok := s.loadKey(w, r)
	if !ok {
		return
	}
	var req struct {
		Confirm       bool `json:"confirm"`
		AcceptLockout bool `json:"accept_lockout"`
	}
	if err := decodeJSON(r, &req); err != nil || !req.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation_required", "Revoking a key requires confirm=true")
		return
	}
	devices := []string{}
	for _, d := range key.Devices {
		if d.State != "removed" {
			devices = append(devices, d.DeviceID)
		}
	}
	if names := s.lastKeyOn(r.Context(), key, devices); len(names) > 0 && !req.AcceptLockout {
		writeError(w, http.StatusConflict, "last_key", lockoutMessage(names))
		return
	}
	// Taking away access must never fail for lack of a permission elsewhere.
	if err := s.store.RevokeSSHKey(r.Context(), key.ID); err != nil {
		writeError(w, http.StatusConflict, "key_revoked", "This key was already revoked")
		return
	}
	s.auditSecurity(r, "", "ssh_key.revoked", "ssh_key", key.ID, map[string]any{"label": key.Label, "fingerprint": key.Fingerprint, "devices": devices})
	s.syncSoon(r.Context(), devices)
	s.keyAnswer(w, r, key.ID, http.StatusOK)
}

func (s *Server) handleDeleteKey(w http.ResponseWriter, r *http.Request) {
	key, ok := s.loadKey(w, r)
	if !ok {
		return
	}
	if slices.ContainsFunc(key.Devices, func(d model.SSHKeyDevice) bool { return d.State != "removed" }) {
		writeError(w, http.StatusConflict, "key_in_use", "The key may still be on a device. Revoke it and wait until every device confirmed.")
		return
	}
	if err := s.store.DeleteSSHKey(r.Context(), key.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to delete the key")
		return
	}
	s.auditSecurity(r, "", "ssh_key.deleted", "ssh_key", key.ID, map[string]any{"label": key.Label, "fingerprint": key.Fingerprint})
	s.hub.Broadcast("security.updated", map[string]string{"part": "keys"})
	w.WriteHeader(http.StatusNoContent)
}
