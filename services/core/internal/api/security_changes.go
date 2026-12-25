package api

// Changes to the SSH server and the firewall of a device. The rights to make
// them belong to the optional helper, or to a person who applies them by hand.
// Orbit makes sure that there is a tested way back in, checks the device again
// afterwards and undoes what nobody confirmed.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/core/internal/audit"
	"github.com/vctr/compute-hub/services/core/internal/auth"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"github.com/vctr/compute-hub/services/core/internal/notify"
	"github.com/vctr/compute-hub/services/core/internal/releases"
	"github.com/vctr/compute-hub/services/core/internal/security"
	"github.com/vctr/compute-hub/services/core/internal/store"
	"golang.org/x/crypto/ssh"
)

const (
	helperTimeout = 2 * time.Minute
	manualWaits   = 24 * time.Hour
	// changeLimit is longer than a helper ever keeps an unconfirmed change.
	changeLimit = 16 * time.Minute
	probeLife   = 20 * time.Minute
	verifyTries = 6
	verifyLimit = 40 * time.Second // the agent waits 90 seconds for the answer
)

// changeMode says how a change can reach a device and, if not on its own, why.
type changeMode struct {
	Mode   string `json:"mode"` // helper, manual or none
	Reason string `json:"reason,omitempty"`
}

func (s *Server) modeFor(rep security.Report, areas ...string) changeMode {
	byHand := func(reason string) changeMode {
		if rep.OS == "windows" {
			return changeMode{"none", reason}
		}
		if _, ok := releases.LoadHelper(s.cfg.ReleaseDir); !ok {
			return changeMode{"none", reason}
		}
		return changeMode{"manual", reason}
	}
	st := rep.Helper.Status
	switch {
	case s.security.signer == nil:
		return changeMode{"none", "The server could not prepare its signing key."}
	case st == nil && rep.Helper.Installed:
		return byHand("The helper on this device does not answer.")
	case st == nil:
		return byHand("The helper is not installed on this device.")
	case st.KeyID != s.keyID():
		return byHand("The helper on this device trusts another server.")
	case !st.Enabled:
		return byHand("The helper is turned off on this device.")
	}
	for _, a := range areas {
		if !slices.Contains(st.Allow, a) {
			return byHand("The policy on this device does not let Orbit change this.")
		}
	}
	return changeMode{Mode: "helper"}
}

func areasOf(c security.Change) []string {
	out := []string{}
	if c.SSH != nil {
		out = append(out, "ssh")
	}
	if c.Firewall != nil {
		out = append(out, "firewall")
	}
	return out
}

// nameRules gives rules an id, by which the helper tells them from foreign ones.
func nameRules(c *security.Change) {
	if c.Firewall == nil || c.Firewall.Rules == nil {
		return
	}
	for i := range *c.Firewall.Rules {
		if r := &(*c.Firewall.Rules)[i]; r.ID == "" {
			b := make([]byte, 5)
			_, _ = rand.Read(b)
			r.ID = "r" + hex.EncodeToString(b)
		}
	}
}

// helper sends a signed command through the agent, which cannot change it.
func (s *Server) helper(ctx context.Context, deviceID string, cmd security.Command) (security.HelperResponse, error) {
	var out struct {
		Response security.HelperResponse `json:"response"`
	}
	if s.security.signer == nil {
		return out.Response, errors.New("the signing key is missing")
	}
	cmd.DeviceID = deviceID
	env, err := s.security.signer.Seal(cmd)
	if err != nil {
		return out.Response, err
	}
	err = s.ask(ctx, deviceID, "helper", map[string]any{"envelope": env}, helperTimeout, &out)
	return out.Response, err
}

// ---------- plan ----------

func (s *Server) changeDevice(w http.ResponseWriter, r *http.Request) (model.Device, security.Report, bool) {
	dev, ok := s.securityDevice(w, r)
	if !ok {
		return dev, security.Report{}, false
	}
	rep, err := s.store.SecurityReport(r.Context(), dev.ID)
	if err != nil {
		writeError(w, http.StatusConflict, "no_report", "Orbit does not know the state of this device yet. Let it be checked first.")
		return dev, rep, false
	}
	return dev, rep, true
}

// handleSecurityPlan shows what a change would do. It writes nothing anywhere.
func (s *Server) handleSecurityPlan(w http.ResponseWriter, r *http.Request) {
	dev, rep, ok := s.changeDevice(w, r)
	if !ok {
		return
	}
	var req struct {
		Change security.Change `json:"change"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	nameRules(&req.Change)
	if err := req.Change.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_change", err.Error())
		return
	}
	mode := s.modeFor(rep, areasOf(req.Change)...)
	steps, _ := security.Compare(req.Change, rep)
	out := map[string]any{"mode": mode, "steps": steps, "warnings": []string{}, "refusal": nil, "checked_on_device": false}
	if mode.Mode == "helper" && s.hub.IsAgentConnected(dev.ID) {
		res, err := s.helper(r.Context(), dev.ID, security.Command{Action: security.ActionPlan, Change: &req.Change, Actor: userFromCtx(r).Email})
		if err != nil {
			writeError(w, http.StatusBadGateway, "helper_failed", "The helper did not answer: "+err.Error())
			return
		}
		out["checked_on_device"] = true
		if res.Plan != nil {
			out["steps"] = res.Plan.Steps
			if res.Plan.Warnings != nil {
				out["warnings"] = res.Plan.Warnings
			}
		}
		if !res.OK {
			out["refusal"] = map[string]string{"code": res.Code, "message": res.Message}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// ---------- start ----------

func (s *Server) handleCreateChange(w http.ResponseWriter, r *http.Request) {
	dev, rep, ok := s.changeDevice(w, r)
	if !ok {
		return
	}
	var req struct {
		Change   security.Change `json:"change"`
		BackupID string          `json:"backup_id"`
		Mode     string          `json:"mode"` // manual to apply it by hand anyway
		Password string          `json:"password"`
		Confirm  bool            `json:"confirm"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	c := model.SecurityChange{ID: auth.GenerateID("chg"), DeviceID: dev.ID, Kind: "change", Change: req.Change, RequestedBy: userFromCtx(r).Email, UserID: userFromCtx(r).ID}
	areas := areasOf(req.Change)
	if req.BackupID != "" {
		st := rep.Helper.Status
		if !req.Change.Empty() || st == nil {
			writeError(w, http.StatusBadRequest, "invalid_change", "Going back to a backup needs the helper and no other change")
			return
		}
		i := slices.IndexFunc(st.Backups, func(b security.Backup) bool { return b.ID == req.BackupID })
		if i < 0 {
			writeError(w, http.StatusNotFound, "not_found", "This backup is not on the device")
			return
		}
		c.Kind, c.BackupID, areas = "restore", req.BackupID, st.Backups[i].Areas
	} else {
		nameRules(&c.Change)
		if err := c.Change.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_change", err.Error())
			return
		}
		c.Steps, _ = security.Compare(c.Change, rep)
	}
	mode := s.modeFor(rep, areas...)
	if req.Mode == "manual" && mode.Mode == "helper" && rep.OS != "windows" {
		mode.Mode = "manual"
	}
	if mode.Mode == "none" || mode.Mode == "manual" && c.Kind == "restore" {
		writeError(w, http.StatusConflict, "not_possible", mode.Reason+" Install or allow it on the device with: compute-hub-agent helper setup")
		return
	}
	if mode.Mode == "helper" && !s.hub.IsAgentConnected(dev.ID) {
		writeError(w, http.StatusConflict, "device_offline", "The device is offline")
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation_required", "Changing the security settings requires confirm=true")
		return
	}
	if !s.confirmPassword(w, r, req.Password) {
		return
	}

	s.security.deciding.Lock()
	defer s.security.deciding.Unlock()
	open, err := s.store.OpenSecurityChanges(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the changes")
		return
	}
	if slices.ContainsFunc(open, func(o model.SecurityChange) bool { return o.DeviceID == dev.ID }) {
		writeError(w, http.StatusConflict, "busy", "Another change on this device is not finished yet")
		return
	}
	c.Mode, c.Status = mode.Mode, model.ChangeChecking
	deadline := time.Now().Add(changeLimit).UTC()
	if c.Mode == "manual" {
		c.Status, deadline = model.ChangeWaiting, time.Now().Add(manualWaits).UTC()
	}
	c.Deadline = &deadline
	if c, err = s.store.CreateSecurityChange(r.Context(), c); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to save the change")
		return
	}
	s.auditSecurity(r, dev.ID, "security.change_requested", "security_change", c.ID, map[string]any{"mode": c.Mode, "kind": c.Kind, "steps": c.Steps, "backup_id": c.BackupID})
	s.announceChange(c)
	if c.Mode == "helper" {
		go s.carryOut(context.WithoutCancel(r.Context()), dev, rep, c)
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"change": c})
}

func (s *Server) announceChange(c model.SecurityChange) {
	s.hub.Broadcast("security.change", map[string]string{"id": c.ID, "device_id": c.DeviceID, "status": c.Status})
}

func (s *Server) saveChange(ctx context.Context, c *model.SecurityChange) {
	next, err := s.store.UpdateSecurityChange(ctx, *c)
	if err != nil {
		s.logger.Warn("a security change could not be stored", "change", c.ID, "error", err)
		return
	}
	*c = next
	s.announceChange(*c)
}

// finish ends a change, records it and looks at the device again. Whoever
// watches hears it at once; everybody else gets a message if it went wrong.
func (s *Server) finish(ctx context.Context, c model.SecurityChange, status, message string, tell bool) {
	c.Status, c.Message, c.Deadline = status, message, nil
	if _, err := s.store.UpdateSecurityChange(ctx, c); err != nil {
		return // already finished some other way
	}
	s.announceChange(c)
	outcome := "success"
	if status != model.ChangeKept {
		outcome = "failure"
	}
	s.audit.Record(ctx, audit.Entry{
		ActorType: "system", ActorEmail: c.RequestedBy, DeviceID: &c.DeviceID, Action: "security.change_" + status, ResourceType: "security_change",
		ResourceID: c.ID, Outcome: outcome, Details: map[string]any{"message": message, "checks": c.Checks, "steps": c.Steps, "change": c.Change},
	})
	dev, err := s.store.GetDevice(ctx, c.DeviceID)
	if err != nil {
		return
	}
	if tell {
		s.send(ctx, notify.Message{Kind: model.NotifySecurity, Title: "A security change on " + dev.Name + " was not kept", Body: message, URL: "/devices/" + dev.ID + "#security", Topic: "change:" + c.ID})
	}
	s.dropProbe(dev.ID)
	if s.hub.IsAgentConnected(dev.ID) {
		go func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
			defer cancel()
			_ = s.syncDeviceKeys(ctx, dev, true)
			_, _ = s.scan(ctx, dev)
		}()
	}
}

// ---------- ways back in ----------

// access is what Orbit could prove about getting into a device.
type access struct {
	signer sshSigner // set when signing in over SSH worked
	agent  bool      // the terminal in Orbit is on and new connections reach the server
	user   string
	ports  []int
}

func (s *Server) dropProbe(deviceID string) {
	s.security.mu.Lock()
	delete(s.security.probes, deviceID)
	s.security.mu.Unlock()
}

func (s *Server) signIn(ctx context.Context, dev model.Device, user string, ports []int, signer sshSigner) error {
	host := dev.TailnetAddress()
	if host == "" {
		host = dev.LANAddress()
	}
	if host == "" {
		return errors.New("no address of this device is known")
	}
	if len(ports) == 0 {
		ports = []int{22}
	}
	var last error
	for _, p := range ports {
		if last = s.security.dial(ctx, host, p, user, signer); last == nil {
			return nil
		}
	}
	return last
}

// waysIn tests how the device can be reached before anything changes there.
func (s *Server) waysIn(ctx context.Context, dev model.Device, rep security.Report) (access, []model.ChangeCheck) {
	a, checks := access{user: rep.User}, []model.ChangeCheck{}
	add := func(name string, err error, skipped, ok string) {
		switch {
		case skipped != "":
			checks = append(checks, model.ChangeCheck{Name: name, Result: "skipped", Detail: skipped})
		case err != nil:
			checks = append(checks, model.ChangeCheck{Name: name, Result: "failed", Detail: err.Error()})
		default:
			checks = append(checks, model.ChangeCheck{Name: name, Result: "ok", Detail: ok})
		}
	}
	const viaSSH, viaOrbit = "Sign in with SSH", "Orbit terminal"
	switch {
	case rep.SSH == nil || !rep.SSH.Running:
		add(viaSSH, nil, "The SSH server is not running.", "")
	case !dev.Capabilities.SSHKeys:
		add(viaSSH, nil, "Orbit may not add a key for the test on this device.", "")
	default:
		if rep.SSH.Config != nil {
			a.ports = rep.SSH.Config.Ports
		}
		signer, err := s.placeProbe(ctx, dev)
		if err == nil {
			err = s.signIn(ctx, dev, rep.User, a.ports, signer)
		}
		if err == nil {
			a.signer = signer
		}
		add(viaSSH, err, "", "Signing in as "+rep.User+" with a key works.")
	}
	if !dev.Capabilities.Terminal {
		add(viaOrbit, nil, "The terminal is not allowed on this device.", "")
	} else {
		err := s.ask(ctx, dev.ID, "reach", nil, 20*time.Second, nil)
		a.agent = err == nil
		add(viaOrbit, err, "", "The device reaches Orbit with a new connection.")
	}
	return a, checks
}

// placeProbe puts a key on the device that exists only for this test and only
// in the memory of the server.
func (s *Server) placeProbe(ctx context.Context, dev model.Device) (sshSigner, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, err
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return nil, err
	}
	until := time.Now().Add(probeLife).UTC()
	s.security.mu.Lock()
	s.security.probes[dev.ID] = keyGrant{ID: "probe", Label: "Orbit test key", ExpiresAt: &until, Probe: true,
		PublicKey: sshPub.Type() + " " + base64.StdEncoding.EncodeToString(sshPub.Marshal())}
	s.security.mu.Unlock()
	if err := s.syncDeviceKeys(ctx, dev, true); err != nil {
		s.dropProbe(dev.ID)
		return nil, errors.New("the key for the test could not be added: " + err.Error())
	}
	return signer, nil
}

// expectSSH reports whether signing in with the test key should still work
// after the change, and on which ports.
func (a access) after(c security.Change) (bool, []int) {
	ports := a.ports
	if a.signer == nil {
		return false, ports
	}
	if c.SSH != nil {
		if c.SSH.Ports != nil {
			ports = c.SSH.Ports
		}
		if c.SSH.PubkeyAuth != nil && !*c.SSH.PubkeyAuth {
			return false, ports
		}
		if c.SSH.AllowUsers != nil && len(*c.SSH.AllowUsers) > 0 && !slices.Contains(*c.SSH.AllowUsers, a.user) {
			return false, ports
		}
	}
	return true, ports
}

// verify tests the ways in again with new connections. A firewall or an SSH
// server needs a moment to take over, so it tries a few times.
func (s *Server) verify(ctx context.Context, dev model.Device, a access, c security.Change) ([]model.ChangeCheck, error) {
	expect, ports := a.after(c)
	checks, errReach, errSSH := []model.ChangeCheck{}, error(nil), error(nil)
	started := time.Now()
	for try := range verifyTries {
		if try > 0 {
			if time.Since(started) > verifyLimit {
				break
			}
			time.Sleep(s.security.pause)
		}
		errReach, errSSH = s.ask(ctx, dev.ID, "reach", nil, 15*time.Second, nil), nil
		if expect {
			errSSH = s.signIn(ctx, dev, a.user, ports, a.signer)
		}
		if errReach == nil && errSSH == nil {
			break
		}
	}
	add := func(name string, err error, ok string) {
		if err != nil {
			checks = append(checks, model.ChangeCheck{Name: name, Result: "failed", Detail: err.Error()})
			return
		}
		checks = append(checks, model.ChangeCheck{Name: name, Result: "ok", Detail: ok})
	}
	add("New connection to Orbit", errReach, "The device still reaches Orbit.")
	if expect {
		add("Sign in with SSH again", errSSH, "Signing in as "+a.user+" still works.")
	} else {
		why := "It was not possible before the change either."
		if a.signer != nil {
			why = "The change does not leave this way in to the test account."
		}
		checks = append(checks, model.ChangeCheck{Name: "Sign in with SSH again", Result: "skipped", Detail: why})
	}
	return checks, errors.Join(errReach, errSSH)
}

// ---------- with the helper ----------

func (s *Server) carryOut(ctx context.Context, dev model.Device, rep security.Report, c model.SecurityChange) {
	ways, checks := s.waysIn(ctx, dev, rep)
	c.Checks = checks
	expect, _ := ways.after(c.Change)
	if !expect && !ways.agent {
		s.finish(ctx, c, model.ChangeRefused, "Orbit found no second way into this device that would survive the change, so nothing was changed. Allow SSH keys or the terminal on the device, or apply the change there by hand.", false)
		return
	}
	c.Status = model.ChangeApplying
	s.saveChange(ctx, &c)

	cmd := security.Command{Action: security.ActionApply, ChangeID: c.ID, Change: &c.Change, KeepAfter: int(security.KeepWithin.Seconds()), Actor: c.RequestedBy}
	if c.Kind == "restore" {
		cmd.Action, cmd.Change, cmd.BackupID = security.ActionRestore, nil, c.BackupID
	}
	res, err := s.helper(ctx, dev.ID, cmd)
	var refused agentError
	switch {
	case errors.As(err, &refused):
		s.finish(ctx, c, model.ChangeRefused, "The helper could not be reached on the device; nothing was changed: "+err.Error(), false)
		return
	case err != nil:
		// The connection broke in the middle. The helper undoes the change
		// unless it is confirmed, so the safe answer is to wait and see.
		c.Message = "The connection to the device was lost while applying. Without a confirmation the helper undoes the change on its own."
	case !res.OK:
		status := map[string]string{"rolled_back": model.ChangeUndone, "rollback_failed": model.ChangeFailed}[res.Code]
		if status == "" {
			status = model.ChangeRefused
		}
		s.finish(ctx, c, status, res.Message, status == model.ChangeFailed)
		return
	default:
		if res.Plan != nil {
			c.Steps = res.Plan.Steps
		}
		if st := res.Status; st != nil && st.Pending != nil {
			c.Deadline = &st.Pending.Deadline
		}
		if c.Kind == "restore" && res.Status != nil && res.Status.SSH != nil {
			ways.ports = res.Status.SSH.Ports // the backup may bring back another port
		}
	}
	c.Status = model.ChangeVerifying
	s.saveChange(ctx, &c)
	after, err := s.verify(ctx, dev, ways, c.Change)
	c.Checks = append(c.Checks, after...)
	if err == nil {
		c.Status, c.Message = model.ChangeConfirm, ""
		s.saveChange(ctx, &c)
		return
	}
	message := "A check failed after the change (" + strings.ReplaceAll(err.Error(), "\n", "; ") + "), so it was undone."
	if res, uerr := s.helper(ctx, dev.ID, security.Command{Action: security.ActionRollback, ChangeID: c.ID, Actor: "Orbit"}); uerr == nil && (res.OK || res.Code == "not_pending") {
		s.finish(ctx, c, model.ChangeUndone, message, true)
		return
	}
	c.Message = "A check failed after the change and the device does not answer. The helper undoes the change on its own."
	s.saveChange(ctx, &c)
}

// ---------- keep or undo ----------

func (s *Server) decidable(w http.ResponseWriter, r *http.Request) (model.SecurityChange, bool) {
	c, err := s.store.SecurityChange(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "Change not found")
		return c, false
	}
	return c, s.allowed(w, r, userFromCtx(r), c.DeviceID, model.PermSecurity)
}

func (s *Server) handleKeepChange(w http.ResponseWriter, r *http.Request) {
	s.security.deciding.Lock()
	defer s.security.deciding.Unlock()
	c, ok := s.decidable(w, r)
	if !ok {
		return
	}
	if c.Mode != "helper" || c.Status != model.ChangeConfirm {
		writeError(w, http.StatusConflict, "not_waiting", "This change is not waiting for a confirmation here")
		return
	}
	res, err := s.helper(r.Context(), c.DeviceID, security.Command{Action: security.ActionKeep, ChangeID: c.ID, Actor: userFromCtx(r).Email})
	switch {
	case err != nil:
		writeError(w, http.StatusBadGateway, "helper_failed", "The device did not take the confirmation: "+err.Error())
		return
	case res.Code == "not_pending":
		s.finish(context.WithoutCancel(r.Context()), c, model.ChangeUndone, "It was undone before the confirmation arrived.", false)
	case !res.OK:
		writeError(w, http.StatusBadGateway, "helper_failed", res.Message)
		return
	default:
		s.auditSecurity(r, c.DeviceID, "security.change_confirmed", "security_change", c.ID, nil)
		s.finish(context.WithoutCancel(r.Context()), c, model.ChangeKept, "Confirmed by "+userFromCtx(r).Email, false)
	}
	s.changeAnswer(w, r, c.ID)
}

func (s *Server) changeAnswer(w http.ResponseWriter, r *http.Request, id string) {
	c, err := s.store.SecurityChange(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the change")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"change": c})
}

func (s *Server) handleUndoChange(w http.ResponseWriter, r *http.Request) {
	s.security.deciding.Lock()
	defer s.security.deciding.Unlock()
	c, ok := s.decidable(w, r)
	if !ok {
		return
	}
	by := "by " + userFromCtx(r).Email
	switch {
	case c.Status == model.ChangeWaiting:
		s.finish(context.WithoutCancel(r.Context()), c, model.ChangeRefused, "Withdrawn "+by+". Nothing was changed.", false)
	case c.Mode != "helper":
		writeError(w, http.StatusConflict, "not_waiting", "This change is decided on the device itself")
		return
	case c.Status == model.ChangeConfirm || c.Status == model.ChangeVerifying && c.Message != "":
		res, err := s.helper(r.Context(), c.DeviceID, security.Command{Action: security.ActionRollback, ChangeID: c.ID, Actor: userFromCtx(r).Email})
		if err != nil || !res.OK && res.Code != "not_pending" {
			why := res.Message
			if err != nil {
				why = err.Error()
			}
			writeError(w, http.StatusBadGateway, "helper_failed", "The device did not undo it yet: "+why+". Without a confirmation the helper does it on its own.")
			return
		}
		s.finish(context.WithoutCancel(r.Context()), c, model.ChangeUndone, "Undone "+by, false)
	default:
		writeError(w, http.StatusConflict, "not_waiting", "This change is not waiting for a decision")
		return
	}
	s.changeAnswer(w, r, c.ID)
}

func (s *Server) handleListChanges(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.SecurityChanges(r.Context(), "", 100)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to load the changes")
		return
	}
	list = slices.DeleteFunc(list, func(c model.SecurityChange) bool {
		return !s.permitted(r.Context(), userFromCtx(r), c.DeviceID, model.PermSecurity)
	})
	writeJSON(w, http.StatusOK, map[string]any{"changes": list})
}

// handleHelperOff turns the helper off. Only the device itself can turn it on again.
func (s *Server) handleHelperOff(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.securityDevice(w, r)
	if !ok {
		return
	}
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if err := decodeJSON(r, &req); err != nil || !req.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation_required", "Turning the helper off requires confirm=true")
		return
	}
	res, err := s.helper(r.Context(), dev.ID, security.Command{Action: security.ActionDisable, Actor: userFromCtx(r).Email})
	if err != nil || !res.OK {
		why := res.Message
		if err != nil {
			why = err.Error()
		}
		writeError(w, http.StatusBadGateway, "helper_failed", "The helper was not turned off: "+why)
		return
	}
	s.auditSecurity(r, dev.ID, "security.helper_disabled", "device", dev.ID, nil)
	if _, err := s.scan(context.WithoutCancel(r.Context()), dev); err != nil {
		s.logger.Warn("security report failed", "device_id", dev.ID, "error", err)
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------- unfinished business ----------

// recoverChanges sorts out what a restart of the server interrupted.
func (s *Server) recoverChanges(ctx context.Context) {
	open, err := s.store.OpenSecurityChanges(ctx)
	if err != nil {
		return
	}
	for _, c := range open {
		switch {
		case c.Mode != "helper" || c.Status == model.ChangeConfirm:
		case c.Status == model.ChangeChecking:
			s.finish(ctx, c, model.ChangeRefused, "The server restarted before anything was changed.", true)
		default:
			c.Status, c.Message = model.ChangeVerifying, "The server restarted during the change. Without a confirmation the helper undoes it on its own."
			s.saveChange(ctx, &c)
		}
	}
}

// settleChanges ends changes whose time is over. The helper has undone them by
// then; if it can be asked, it is.
func (s *Server) settleChanges(ctx context.Context, now time.Time) {
	open, err := s.store.OpenSecurityChanges(ctx)
	if err != nil {
		return
	}
	for _, c := range open {
		if c.Deadline == nil || now.Before(c.Deadline.Add(15*time.Second)) || c.Status == model.ChangeChecking && now.Before(c.Deadline.Add(changeLimit)) {
			continue
		}
		if c.Status == model.ChangeWaiting {
			s.finish(ctx, c, model.ChangeRefused, "Nobody applied it on the device within a day. Nothing was changed.", false)
			continue
		}
		if c.Mode == "helper" && s.hub.IsAgentConnected(c.DeviceID) {
			var out struct {
				Response security.HelperResponse `json:"response"`
			}
			if s.ask(ctx, c.DeviceID, "helper_status", nil, 15*time.Second, &out) == nil && out.Response.Status != nil {
				if p := out.Response.Status.Pending; p != nil && p.ChangeID == c.ID {
					if now.Sub(*c.Deadline) > changeLimit {
						s.finish(ctx, c, model.ChangeFailed, "The helper could not undo the change. Go back on the device itself; the helper lists its backups there.", true)
					}
					continue
				}
				s.finish(ctx, c, model.ChangeUndone, "Nobody confirmed the change in time, so the helper undid it.", true)
				continue
			}
		}
		s.finish(ctx, c, model.ChangeUndone, "Nobody confirmed the change in time. It undoes itself on the device; Orbit could not ask the device about it.", true)
	}
}

// ---------- by hand, on the device ----------

func (s *Server) handleAgentServerKey(w http.ResponseWriter, _ *http.Request) {
	if s.security.signer == nil {
		writeError(w, http.StatusServiceUnavailable, "no_key", "The server could not prepare its signing key")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"server_key": s.security.signer.PublicKey()})
}

func (s *Server) agentChange(w http.ResponseWriter, r *http.Request) (model.SecurityChange, bool) {
	c, err := s.store.SecurityChange(r.Context(), r.PathValue("id"))
	if err != nil || c.DeviceID != agentFromCtx(r).ID || c.Mode != "manual" {
		writeError(w, http.StatusNotFound, "not_found", "There is no such change for this device")
		return c, false
	}
	return c, true
}

// handleAgentClaim hands the signed change to the person at the device. They
// still have to grant administrator rights there.
func (s *Server) handleAgentClaim(w http.ResponseWriter, r *http.Request) {
	c, ok := s.agentChange(w, r)
	if !ok {
		return
	}
	if err := s.store.MoveSecurityChange(r.Context(), c.ID, model.ChangeWaiting, model.ChangeChecking); err != nil {
		writeError(w, http.StatusConflict, "not_waiting", "This change was already applied or withdrawn")
		return
	}
	ctx, dev := context.WithoutCancel(r.Context()), agentFromCtx(r)
	deadline := time.Now().Add(changeLimit).UTC()
	c.Status, c.Deadline = model.ChangeChecking, &deadline
	s.saveChange(ctx, &c)
	ways, checks := access{}, []model.ChangeCheck{{Name: "Ways into the device", Result: "skipped", Detail: "The Orbit agent is not connected."}}
	if rep, err := s.store.SecurityReport(ctx, dev.ID); err == nil && s.hub.IsAgentConnected(dev.ID) {
		ways, checks = s.waysIn(ctx, dev, rep)
	}
	s.security.mu.Lock()
	s.security.ways[c.ID] = ways
	s.security.mu.Unlock()
	env, err := s.security.signer.Seal(security.Command{DeviceID: dev.ID, Action: security.ActionApply, ChangeID: c.ID, Change: &c.Change,
		KeepAfter: int(security.KeepWithin.Seconds()), Actor: c.RequestedBy})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to sign the change")
		return
	}
	c.Status, c.Checks = model.ChangeApplying, checks
	s.saveChange(ctx, &c)
	s.audit.Record(ctx, audit.Entry{ActorType: "agent", ActorEmail: dev.Name, DeviceID: &dev.ID, Action: "security.change_claimed", ResourceType: "security_change", ResourceID: c.ID, Outcome: "success", IPAddress: audit.ClientIP(r)})
	writeJSON(w, http.StatusOK, map[string]any{"envelope": env})
}

func (s *Server) handleAgentResult(w http.ResponseWriter, r *http.Request) {
	c, ok := s.agentChange(w, r)
	if !ok {
		return
	}
	var req struct {
		State   string `json:"state"`
		Message string `json:"message"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "Invalid JSON payload")
		return
	}
	if !slices.Contains([]string{model.ChangeApplying, model.ChangeVerifying, model.ChangeConfirm}, c.Status) {
		writeError(w, http.StatusConflict, "not_waiting", "This change is already finished")
		return
	}
	ctx, dev := context.WithoutCancel(r.Context()), agentFromCtx(r)
	s.security.mu.Lock()
	ways := s.security.ways[c.ID]
	if req.State != "applied" {
		delete(s.security.ways, c.ID)
	}
	s.security.mu.Unlock()
	message := strings.TrimSpace(req.Message)
	if len(message) > 300 {
		message = message[:300]
	}
	switch req.State {
	case "applied":
		c.Status = model.ChangeVerifying
		s.saveChange(ctx, &c)
		checks, err := s.verify(ctx, dev, ways, c.Change)
		c.Checks = append(c.Checks, checks...)
		if err != nil {
			c.Message = "A check failed after the change. It is undone on the device."
			s.saveChange(ctx, &c)
			writeJSON(w, http.StatusOK, map[string]any{"verified": false, "message": strings.ReplaceAll(err.Error(), "\n", "; ")})
			return
		}
		c.Status = model.ChangeConfirm
		s.saveChange(ctx, &c)
		say := "The device still reaches Orbit."
		switch expect, _ := ways.after(c.Change); {
		case expect:
			say = "The device still reaches Orbit, and signing in with SSH as " + ways.user + " works."
		default:
			say += " Orbit could not test signing in with SSH. Try it in a second window before you keep the change."
		}
		writeJSON(w, http.StatusOK, map[string]any{"verified": true, "message": say})
		return
	case model.ChangeKept:
		if c.Status != model.ChangeConfirm {
			// The person decided on the device, so this is what is true there.
			message = "Kept on the device although the checks did not pass."
		} else {
			message = "Confirmed on the device"
		}
		s.finish(ctx, c, model.ChangeKept, message, false)
	case model.ChangeUndone, model.ChangeRefused, model.ChangeFailed:
		s.finish(ctx, c, req.State, message, req.State == model.ChangeFailed)
	default:
		writeError(w, http.StatusBadRequest, "invalid_state", "Unknown state")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"verified": false, "message": ""})
}

// ---------- the helper's own release ----------

func (s *Server) handleHelperManifest(w http.ResponseWriter, _ *http.Request) {
	rel, ok := releases.LoadHelper(s.cfg.ReleaseDir)
	if !ok {
		writeError(w, http.StatusNotFound, "no_release", "This Orbit release comes without the helper")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"manifest": base64.StdEncoding.EncodeToString(rel.Manifest), "signature": rel.Signature})
}

func (s *Server) handleHelperFile(w http.ResponseWriter, r *http.Request) {
	if rel, ok := releases.LoadHelper(s.cfg.ReleaseDir); ok {
		if path, listed := rel.HelperFile(s.cfg.ReleaseDir, r.PathValue("platform"), r.PathValue("name")); listed {
			w.Header().Set("Content-Type", "application/octet-stream")
			http.ServeFile(w, r, path)
			return
		}
	}
	writeError(w, http.StatusNotFound, "not_found", "No such file")
}

// lastKeyOn names devices on which nobody could sign in with SSH once this key
// is gone, as far as the last reports tell.
func (s *Server) lastKeyOn(ctx context.Context, key model.SSHKey, deviceIDs []string) []string {
	out := []string{}
	for _, id := range deviceIDs {
		rep, err := s.store.SecurityReport(ctx, id)
		if errors.Is(err, store.ErrNotFound) || err != nil || rep.SSH == nil || !rep.SSH.Running || rep.SSH.Config == nil || rep.SSH.Config.PasswordAuth {
			continue
		}
		had := slices.ContainsFunc(rep.Keys, func(k security.Key) bool { return k.Fingerprint == key.Fingerprint })
		if !had || len(rep.Keys) > 1 {
			continue
		}
		if dev, err := s.store.GetDevice(ctx, id); err == nil {
			out = append(out, dev.Name)
		}
	}
	return out
}

func lockoutMessage(names []string) string {
	return fmt.Sprintf("This is the last key on %s, where password login is off. Nobody could sign in with SSH there any more. Add another key first, or confirm that you want this.", strings.Join(names, ", "))
}
