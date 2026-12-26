package helper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/firewall"
	"github.com/vctr/compute-hub/services/agent/internal/host"
)

const (
	defaultKeep = 5 * time.Minute
	maxKeep     = 15 * time.Minute
	keepBackups = 20
	maxLogBytes = 5 << 20
)

// Dirs is where the helper keeps its files, all readable by root only.
type Dirs struct {
	Config string // the policy file
	State  string // directory for state, backups and scratch files
	Log    string // audit log, one JSON object per line
	Socket string
}

// state survives a restart, so an unconfirmed change is undone even then.
type state struct {
	Nonces  map[string]time.Time `json:"nonces"`
	Rules   []firewall.Rule      `json:"rules"`
	Pending *pendingState        `json:"pending,omitempty"`
	Backups []Backup             `json:"backups"`
}

type pendingState struct {
	Pending
	RulesBefore []firewall.Rule `json:"rules_before"`
	// SSHAnswered: SSH must answer again after the way back.
	SSHAnswered bool `json:"ssh_answered,omitempty"`
}

// Engine carries out commands, one at a time.
type Engine struct {
	sys  host.System
	dirs Dirs
	cfg  Config
	ssh  *sshServer
	fw   firewall.Engine
	now  func() time.Time

	mu    sync.Mutex
	st    state
	timer *time.Timer
}

func NewEngine(sys host.System, dirs Dirs, cfg Config) (*Engine, error) {
	e := &Engine{sys: sys, dirs: dirs, cfg: cfg, ssh: newSSH(sys), fw: firewall.Detect(sys), now: time.Now}
	raw, err := sys.ReadFile(e.path("state.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if err := json.Unmarshal(raw, &e.st); err != nil {
			return nil, err
		}
	}
	if e.st.Nonces == nil {
		e.st.Nonces = map[string]time.Time{}
	}
	return e, nil
}

func (e *Engine) path(elem ...string) string {
	return joinFor(e.sys, append([]string{e.dirs.State}, elem...)...)
}

func (e *Engine) save() error {
	raw, err := json.Marshal(e.st)
	if err != nil {
		return err
	}
	return e.sys.WriteFile(e.path("state.json"), raw, 0o600)
}

// Start undoes a change that nobody confirmed before the helper or the device
// stopped: whoever made it may be the one who is locked out.
func (e *Engine) Start(ctx context.Context) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.st.Pending != nil {
		_ = e.rollback(ctx, "the device or the helper restarted before the change was confirmed")
	}
}

type logEntry struct {
	Time     time.Time `json:"time"`
	Action   string    `json:"action"`
	Actor    string    `json:"actor,omitempty"`
	ChangeID string    `json:"change_id,omitempty"`
	Outcome  string    `json:"outcome"`
	Detail   string    `json:"detail,omitempty"`
	Steps    []Step    `json:"steps,omitempty"`
}

// log appends to the audit log on the device. It cannot be reached from the
// dashboard, so it also tells the truth about a server that was taken over.
func (e *Engine) log(entry logEntry) {
	entry.Time = e.now().UTC()
	raw, err := json.Marshal(entry)
	if err != nil {
		return
	}
	old, _ := e.sys.ReadFile(e.dirs.Log)
	if len(old) > maxLogBytes {
		_ = e.sys.WriteFile(e.dirs.Log+".1", old, 0o600)
		old = realChanges(old)
	}
	_ = e.sys.WriteFile(e.dirs.Log, append(append(old, raw...), '\n'), 0o600)
}

// realChanges keeps what was really done when a full log starts over. Otherwise
// a server that was taken over could push it out with plans and refused commands.
func realChanges(log []byte) []byte {
	var kept []byte
	for line := range bytes.Lines(log) {
		var entry logEntry
		if json.Unmarshal(line, &entry) == nil && entry.Action != ActionPlan && entry.Outcome != "refused" {
			kept = append(kept, line...)
		}
	}
	for len(kept) > maxLogBytes/2 {
		_, kept, _ = bytes.Cut(kept, []byte{'\n'})
	}
	return kept
}

// Status needs no signature: it changes nothing and holds no secrets.
func (e *Engine) Status(ctx context.Context) Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.status(ctx)
}

func (e *Engine) status(ctx context.Context) Status {
	key, _ := ParseKey(e.cfg.ServerKey)
	st := Status{Version: Version, Enabled: !e.cfg.Disabled, Allow: e.cfg.Allow, AllowWeaken: e.cfg.AllowWeaken, KeyID: KeyID(key), Backups: slices.Clone(e.st.Backups)}
	if st.Allow == nil {
		st.Allow = []string{}
	}
	if st.Backups == nil {
		st.Backups = []Backup{}
	}
	if e.st.Pending != nil {
		p := e.st.Pending.Pending
		st.Pending = &p
	}
	if e.ssh.installed() {
		if eff, err := e.ssh.effective(ctx); err == nil {
			st.SSH = &eff
		}
	}
	if e.fw != nil {
		fw := e.firewallState(ctx)
		st.Firewall = &fw
	}
	return st
}

// firewallState puts back the details of Orbit's rules, which firewalls print
// in their own way. A rule somebody removed by hand is left out.
func (e *Engine) firewallState(ctx context.Context) firewall.State {
	st := e.fw.Read(ctx)
	if st.Engine == "firewalld" {
		st.Rules = slices.Clone(e.st.Rules)
	} else {
		present := []firewall.Rule{}
		for _, known := range e.st.Rules {
			if slices.ContainsFunc(st.Rules, func(r firewall.Rule) bool { return r.ID == known.ID }) {
				present = append(present, known)
			}
		}
		st.Rules = present
	}
	if st.Rules == nil {
		st.Rules = []firewall.Rule{}
	}
	return st
}

// Handle checks a signed command and carries it out.
func (e *Engine) Handle(ctx context.Context, env Envelope) Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now()
	key, err := ParseKey(e.cfg.ServerKey)
	if err != nil {
		return failure(err)
	}
	cmd, err := Open(key, e.cfg.DeviceID, env, now)
	if err != nil {
		e.log(logEntry{Action: "unknown", Outcome: "refused", Detail: err.Error()})
		return failure(err)
	}
	for nonce, at := range e.st.Nonces {
		if now.Sub(at) > 3*maxCommandAge {
			delete(e.st.Nonces, nonce)
		}
	}
	if _, used := e.st.Nonces[cmd.Nonce]; used {
		err := refuse("replayed", "This command was already used.")
		e.log(logEntry{Action: cmd.Action, Actor: cmd.Actor, ChangeID: cmd.ChangeID, Outcome: "refused", Detail: err.Error()})
		return failure(err)
	}
	e.st.Nonces[cmd.Nonce] = now
	if err := e.save(); err != nil {
		return failure(err)
	}

	plan, err := e.run(ctx, cmd)
	entry := logEntry{Action: cmd.Action, Actor: cmd.Actor, ChangeID: cmd.ChangeID, Outcome: "ok"}
	if plan != nil {
		entry.Steps = plan.Steps
	}
	if err != nil {
		entry.Outcome, entry.Detail = "refused", err.Error()
		e.log(entry)
		res := failure(err)
		res.Plan = plan
		return res
	}
	e.log(entry)
	st := e.status(ctx)
	return Response{OK: true, Plan: plan, Status: &st}
}

func failure(err error) Response {
	var r Refusal
	if errors.As(err, &r) {
		return Response{Code: r.Code, Message: r.Message}
	}
	return Response{Code: "failed", Message: err.Error()}
}

func (e *Engine) run(ctx context.Context, cmd Command) (*Plan, error) {
	switch cmd.Action {
	case ActionPlan:
		plan, _, err := e.plan(ctx, cmd.Change)
		return plan, err
	case ActionApply:
		return e.apply(ctx, cmd)
	case ActionRestore:
		return nil, e.restore(ctx, cmd)
	case ActionKeep:
		if e.st.Pending == nil || e.st.Pending.ChangeID != cmd.ChangeID {
			return nil, refuse("not_pending", "There is nothing left to keep: the change was already undone.")
		}
		e.stopTimer()
		e.st.Pending = nil
		return nil, e.save()
	case ActionRollback:
		if e.st.Pending == nil || e.st.Pending.ChangeID != cmd.ChangeID {
			return nil, refuse("not_pending", "This change is not waiting for a confirmation.")
		}
		return nil, e.rollback(ctx, "requested by "+cmd.Actor)
	case ActionDisable:
		if e.st.Pending != nil {
			if err := e.rollback(ctx, "the helper was turned off"); err != nil {
				return nil, err
			}
		}
		e.cfg.Disabled = true
		return nil, SaveConfig(e.sys, e.dirs.Config, e.cfg)
	}
	return nil, refuse("bad_command", "The helper does not know the action %q.", cmd.Action)
}

// permitted applies the policy of this device.
func (e *Engine) permitted(areas []string) error {
	if e.cfg.Disabled {
		return refuse("disabled", "The helper is turned off on this device. Turn it on there with: %s", localCommand(e.sys.OS(), "enable"))
	}
	for _, a := range areas {
		if !slices.Contains(e.cfg.Allow, a) {
			return refuse("not_allowed", "The policy on this device does not allow changes to %s. Allow them there with: %s", a, localCommand(e.sys.OS(), "policy --allow "+strings.Join(append(slices.Clone(e.cfg.Allow), a), ",")))
		}
	}
	return nil
}

func (c *Change) areas() []string {
	var out []string
	if c != nil && c.SSH != nil && !c.SSH.Empty() {
		out = append(out, "ssh")
	}
	if c != nil && c.Firewall != nil && !c.Firewall.Empty() {
		out = append(out, "firewall")
	}
	return out
}

// plan works out what would change and refuses what must not happen. It writes nothing.
func (e *Engine) plan(ctx context.Context, c *Change) (*Plan, []string, error) {
	areas := c.areas()
	if len(areas) == 0 {
		return nil, nil, refuse("empty", "The change is empty.")
	}
	if err := e.permitted(areas); err != nil {
		return nil, nil, err
	}
	plan := &Plan{Steps: []Step{}}
	sshPorts, sshUp := []int{22}, false
	if e.ssh.installed() {
		if now, err := e.ssh.effective(ctx); err == nil {
			sshPorts, sshUp = now.Ports, e.ssh.answering(ctx, now.Ports)
		}
	}
	var fw firewall.State
	if e.fw != nil {
		fw = e.firewallState(ctx)
	}
	if slices.Contains(areas, "ssh") {
		if !e.ssh.installed() {
			return nil, nil, refuse("no_ssh", "No SSH server is installed on this device.")
		}
		now, err := e.ssh.effective(ctx)
		if err != nil {
			return nil, nil, refuse("unreadable", "The current SSH configuration has an error; repair it first: %s", err)
		}
		next, warnings, err := e.ssh.check(ctx, *c.SSH, now, e.dirs.State)
		if err != nil {
			return nil, nil, err
		}
		sshPorts = next.Ports
		plan.Steps = append(plan.Steps, sshSteps(now, *c.SSH)...)
		plan.Warnings = append(plan.Warnings, warnings...)
	}
	if slices.Contains(areas, "firewall") {
		if e.fw == nil {
			return nil, nil, refuse("no_firewall", "Orbit knows no firewall on this device. On Linux it works with ufw and firewalld.")
		}
		if err := c.Firewall.Validate(e.fw.Features()); err != nil {
			return nil, nil, refuse("invalid", "%s", err)
		}
		plan.Steps = append(plan.Steps, firewallSteps(fw, *c.Firewall)...)
		fw = fw.After(*c.Firewall)
	}
	if e.fw != nil && sshUp && fw.Enabled != nil && *fw.Enabled {
		for _, p := range sshPorts {
			if !fw.Admits(p) {
				return plan, nil, refuse("lockout", "The firewall would block SSH on port %d. Add a rule that lets it in, for example from your Tailscale network.", p)
			}
		}
	}
	if !e.cfg.AllowWeaken {
		for _, step := range plan.Steps {
			if step.Weakens {
				return plan, nil, refuse("weakens", "“%s: %s” lowers the protection, which the policy on this device does not allow. To permit it, run there: %s", step.Setting, step.To, localCommand(e.sys.OS(), "policy --allow-weaken=true"))
			}
		}
	}
	return plan, areas, nil
}

func (e *Engine) apply(ctx context.Context, cmd Command) (*Plan, error) {
	if e.st.Pending != nil {
		return nil, refuse("busy", "Another change is waiting for its confirmation.")
	}
	if cmd.ChangeID == "" {
		return nil, refuse("bad_command", "The change has no id.")
	}
	plan, areas, err := e.plan(ctx, cmd.Change)
	if err != nil {
		return plan, err
	}
	if len(plan.Steps) == 0 {
		return plan, refuse("nothing", "The device is already set up this way.")
	}
	summary := []string{}
	for _, s := range plan.Steps {
		summary = append(summary, s.Setting+": "+s.To)
	}
	if err := e.begin(ctx, cmd, areas, strings.Join(summary, "; ")); err != nil {
		return plan, err
	}
	// From here on every way out either waits for the confirmation or undoes it.
	if err := e.carryOut(ctx, *cmd.Change, areas); err != nil {
		return plan, e.undoAfter(ctx, err)
	}
	e.arm(cmd.KeepAfter)
	return plan, e.save()
}

func (e *Engine) carryOut(ctx context.Context, c Change, areas []string) error {
	// The firewall opens a new SSH port before the SSH server moves to it.
	if slices.Contains(areas, "firewall") {
		if err := e.fw.Apply(ctx, *c.Firewall, e.st.Rules); err != nil {
			return err
		}
		if c.Firewall.Rules != nil {
			e.st.Rules = *c.Firewall.Rules
		}
		if c.Firewall.Enabled != nil {
			if now := e.fw.Read(ctx); now.Enabled != nil && *now.Enabled != *c.Firewall.Enabled {
				return errors.New("the firewall did not take over the change")
			}
		}
	}
	if slices.Contains(areas, "ssh") {
		if err := e.ssh.apply(ctx, *c.SSH); err != nil {
			return err
		}
		return e.ssh.verify(ctx, *c.SSH, e.st.Pending.SSHAnswered)
	}
	return nil
}

func (e *Engine) sshAnswers(ctx context.Context) bool {
	if !e.ssh.installed() {
		return false
	}
	now, err := e.ssh.effective(ctx)
	return err == nil && e.ssh.answering(ctx, now.Ports)
}

// begin saves the current files and notes the change as unconfirmed before the
// first byte is written, so even a crash in the middle is undone.
func (e *Engine) begin(ctx context.Context, cmd Command, areas []string, summary string) error {
	id := e.now().UTC().Format("20060102-150405") + "-" + cmd.Nonce[:6]
	dir := e.path("backups", id)
	if m, ok := e.sys.(interface{ MkdirAll(string) error }); ok {
		if err := m.MkdirAll(dir); err != nil {
			return err
		}
	}
	if slices.Contains(areas, "ssh") {
		if err := e.ssh.backup(dir); err != nil {
			return refuse("backup", "The backup failed, nothing was changed: %s", err)
		}
	}
	if slices.Contains(areas, "firewall") {
		rules, _ := json.Marshal(e.st.Rules)
		if err := errors.Join(e.fw.Backup(ctx, dir), e.sys.WriteFile(joinFor(e.sys, dir, "rules.json"), rules, 0o600)); err != nil {
			return refuse("backup", "The backup failed, nothing was changed: %s", err)
		}
	}
	e.st.Backups = append(e.st.Backups, Backup{ID: id, ChangeID: cmd.ChangeID, CreatedAt: e.now().UTC(), Areas: areas, Summary: "Before: " + summary})
	for len(e.st.Backups) > keepBackups {
		if r, ok := e.sys.(interface{ RemoveAll(string) error }); ok {
			_ = r.RemoveAll(e.path("backups", e.st.Backups[0].ID))
		}
		e.st.Backups = e.st.Backups[1:]
	}
	e.st.Pending = &pendingState{Pending: Pending{ChangeID: cmd.ChangeID, BackupID: id, Deadline: e.now().Add(maxKeep).UTC()}, RulesBefore: slices.Clone(e.st.Rules), SSHAnswered: e.sshAnswers(ctx)}
	if err := e.save(); err != nil {
		e.st.Pending = nil
		return err
	}
	return nil
}

// arm starts the countdown after which the change is undone.
func (e *Engine) arm(seconds int) {
	keep := time.Duration(seconds) * time.Second
	if keep <= 0 {
		keep = defaultKeep
	}
	keep = min(max(keep, 30*time.Second), maxKeep)
	e.st.Pending.Deadline = e.now().Add(keep).UTC()
	id := e.st.Pending.ChangeID
	e.stopTimer()
	e.timer = time.AfterFunc(keep, func() { e.expire(id) })
}

func (e *Engine) expire(changeID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.st.Pending != nil && e.st.Pending.ChangeID == changeID {
		_ = e.rollback(context.Background(), "nobody confirmed the change in time")
	}
}

func (e *Engine) stopTimer() {
	if e.timer != nil {
		e.timer.Stop()
		e.timer = nil
	}
}

func (e *Engine) undoAfter(ctx context.Context, cause error) error {
	if err := e.rollback(ctx, cause.Error()); err != nil {
		return refuse("rollback_failed", "%s. Undoing it failed too: %s. The backup is in %s.", cause, err, e.path("backups"))
	}
	return refuse("rolled_back", "The change was undone: %s", cause)
}

// rollback puts the saved files back. If that fails it stays pending, and the
// next start tries again.
func (e *Engine) rollback(ctx context.Context, reason string) error {
	p := e.st.Pending
	e.stopTimer()
	// A caller that goes away must not stop the way back.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	err := e.restoreFiles(ctx, p.BackupID)
	if p.SSHAnswered {
		err = errors.Join(err, e.ssh.comeBack(ctx))
	}
	entry := logEntry{Action: "rolled_back", ChangeID: p.ChangeID, Outcome: "ok", Detail: reason}
	if err != nil {
		entry.Outcome, entry.Detail = "failed", reason+": "+err.Error()
		e.log(entry)
		return err
	}
	e.st.Rules = p.RulesBefore
	e.st.Pending = nil
	e.log(entry)
	return e.save()
}

func (e *Engine) restoreFiles(ctx context.Context, id string) error {
	i := slices.IndexFunc(e.st.Backups, func(b Backup) bool { return b.ID == id })
	if i < 0 {
		return errors.New("the backup is gone")
	}
	dir := e.path("backups", id)
	var errs []error
	// Both are tried: a broken firewall must not keep SSH from coming back.
	if slices.Contains(e.st.Backups[i].Areas, "firewall") {
		errs = append(errs, e.fw.Restore(ctx, dir))
	}
	if slices.Contains(e.st.Backups[i].Areas, "ssh") {
		errs = append(errs, e.ssh.restore(ctx, dir))
	}
	return errors.Join(errs...)
}

// restore goes back to an older backup. It is a change like any other: it is
// backed up first and undone unless confirmed.
func (e *Engine) restore(ctx context.Context, cmd Command) error {
	if e.st.Pending != nil {
		return refuse("busy", "Another change is waiting for its confirmation.")
	}
	i := slices.IndexFunc(e.st.Backups, func(b Backup) bool { return b.ID == cmd.BackupID })
	if i < 0 {
		return refuse("no_backup", "This backup no longer exists on the device.")
	}
	b := e.st.Backups[i]
	if err := e.permitted(b.Areas); err != nil {
		return err
	}
	// An older state may be less strict. That needs the same permission.
	if !e.cfg.AllowWeaken {
		return refuse("weakens", "An older state may lower the protection, which the policy on this device does not allow. Go back on the device itself with: %s", localCommand(e.sys.OS(), "restore "+b.ID))
	}
	if cmd.ChangeID == "" {
		return refuse("bad_command", "The change has no id.")
	}
	if err := e.begin(ctx, cmd, b.Areas, "backup of "+b.CreatedAt.Format("2 Jan 2006 15:04")+" restored"); err != nil {
		return err
	}
	if err := e.restoreFiles(ctx, b.ID); err != nil {
		return e.undoAfter(ctx, err)
	}
	if slices.Contains(b.Areas, "firewall") {
		raw, err := e.sys.ReadFile(joinFor(e.sys, e.path("backups", b.ID), "rules.json"))
		var rules []firewall.Rule
		if err == nil && json.Unmarshal(raw, &rules) == nil {
			e.st.Rules = rules
		}
	}
	if e.ssh.installed() {
		if now, err := e.ssh.effective(ctx); err != nil {
			return e.undoAfter(ctx, err)
		} else if !now.PasswordAuth && !now.PubkeyAuth {
			return e.undoAfter(ctx, errors.New("nobody could sign in with that state"))
		}
		if e.st.Pending.SSHAnswered {
			if err := e.ssh.comeBack(ctx); err != nil {
				return e.undoAfter(ctx, err)
			}
		}
	}
	e.arm(cmd.KeepAfter)
	return e.save()
}

// LocalRestore goes back to a backup on the word of an administrator who sits
// at the device. It is final, because nobody can be locked out of a keyboard.
func (e *Engine) LocalRestore(ctx context.Context, id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.st.Pending != nil {
		if err := e.rollback(ctx, "a backup is restored on the device"); err != nil {
			return err
		}
	}
	i := slices.IndexFunc(e.st.Backups, func(b Backup) bool { return b.ID == id })
	if i < 0 {
		return refuse("no_backup", "There is no backup %q.", id)
	}
	b := e.st.Backups[i]
	cmd := Command{Nonce: "local-restore", ChangeID: "local-" + b.ID, Actor: "local administrator"}
	if err := e.begin(ctx, cmd, b.Areas, "backup of "+b.CreatedAt.Format("2 Jan 2006 15:04")+" restored"); err != nil {
		return err
	}
	if err := e.restoreFiles(ctx, b.ID); err != nil {
		return e.undoAfter(ctx, err)
	}
	if raw, err := e.sys.ReadFile(joinFor(e.sys, e.path("backups", b.ID), "rules.json")); err == nil {
		var rules []firewall.Rule
		if json.Unmarshal(raw, &rules) == nil {
			e.st.Rules = rules
		}
	}
	e.st.Pending = nil
	e.log(logEntry{Action: "local_restore", Actor: cmd.Actor, ChangeID: cmd.ChangeID, Outcome: "ok"})
	return e.save()
}

// PendingChange returns the change that waits for its confirmation.
func (e *Engine) PendingChange() *Pending {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.st.Pending == nil {
		return nil
	}
	p := e.st.Pending.Pending
	return &p
}

// Once carries out one command with an administrator at the device instead of
// an installed helper. confirm shows the plan before anything is written.
func (e *Engine) Once(ctx context.Context, env Envelope, confirm func(Plan) bool) error {
	key, err := ParseKey(e.cfg.ServerKey)
	if err != nil {
		return err
	}
	cmd, err := Open(key, e.cfg.DeviceID, env, e.now())
	if err != nil {
		return err
	}
	if cmd.Action != ActionApply {
		return refuse("bad_command", "Only a change can be applied by hand.")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.st.Pending != nil {
		// Left over from a run that was cut off.
		if err := e.rollback(ctx, "an earlier change by hand was never confirmed"); err != nil {
			return err
		}
	}
	plan, _, err := e.plan(ctx, cmd.Change)
	if err != nil {
		return err
	}
	if !confirm(*plan) {
		return refuse("declined", "Nothing was changed.")
	}
	plan, err = e.apply(ctx, cmd)
	entry := logEntry{Action: "apply_by_hand", Actor: cmd.Actor, ChangeID: cmd.ChangeID, Outcome: "ok", Steps: plan.Steps}
	if err != nil {
		entry.Outcome, entry.Detail = "refused", err.Error()
	}
	e.log(entry)
	return err
}

// Finish keeps or undoes the change of Once. It reports whether it was kept.
func (e *Engine) Finish(ctx context.Context, keep bool) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.st.Pending == nil {
		return false, nil // the time ran out
	}
	if !keep {
		return false, e.rollback(ctx, "undone at the device")
	}
	e.stopTimer()
	e.log(logEntry{Action: ActionKeep, ChangeID: e.st.Pending.ChangeID, Outcome: "ok"})
	e.st.Pending = nil
	return true, e.save()
}
