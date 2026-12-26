// Package ci runs single-job GitHub Actions runners in throwaway containers.
// The control plane decides what runs where; this package decides what is
// allowed on this machine.
package ci

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "embed"

	"github.com/vctr/compute-hub/services/agent/internal/metrics"
	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

const (
	DefaultImage = "ghcr.io/actions/actions-runner:latest"
	namePrefix   = "orbit-ci-"
	label        = "orbit.ci"
	maxLines     = 5000
)

//go:embed entrypoint.sh
var entrypoint string

var (
	nameRE = regexp.MustCompile(`^orbit-[0-9a-f]{12}$`)
	jitRE  = regexp.MustCompile(`^[A-Za-z0-9+/=_-]+$`)
)

// Options are the local opt-in and its ceilings. Nothing the server sends can
// raise them.
type Options struct {
	Enabled   bool
	CPUs      int // 0 means half of the runtime's
	MemoryMB  int // 0 means half of the runtime's
	MaxJobs   int
	Image     string
	AllowSudo bool // lets jobs use sudo inside their container
}

// Request is one runner to start.
type Request struct {
	Name       string `json:"name"`
	JITConfig  string `json:"jit_config"`
	CPUs       int    `json:"cpus"`
	MemoryMB   int    `json:"memory_mb"`
	MaxMinutes int    `json:"max_minutes"`
	// Primary marks the machine that also runs Orbit, where jobs must yield.
	Primary bool `json:"primary"`
}

// Status is what the server is told about a runner.
type Status struct {
	Name    string `json:"name"`
	State   string `json:"state"` // running, exited or failed
	Message string `json:"message,omitempty"`
}

// LogBatch carries output lines of a runner.
type LogBatch struct {
	Name  string   `json:"name"`
	Lines []string `json:"lines"`
}

// Send delivers a message of the given type to the server.
type Send func(typ string, payload any) error

type job struct {
	req    Request
	cancel context.CancelCauseFunc
}

type Manager struct {
	opts   Options
	logger *slog.Logger

	mu      sync.Mutex
	jobs    map[string]*job
	send    Send
	pending []Status // results that could not be delivered
	wg      sync.WaitGroup
	closed  bool

	engine     engine
	engineErr  error
	checkedAt  time.Time
	pulledAt   time.Time
	cleanedOld bool

	detect func(context.Context) (engine, error) // replaced in tests
}

func New(opts Options, logger *slog.Logger) *Manager {
	if opts.Image == "" {
		opts.Image = DefaultImage
	}
	if opts.MaxJobs <= 0 {
		opts.MaxJobs = 1
	}
	return &Manager{opts: opts, logger: logger, jobs: map[string]*job{}, detect: detect}
}

// SetSender installs the current connection and delivers what is waiting.
func (m *Manager) SetSender(send Send) {
	m.mu.Lock()
	m.send = send
	var waiting []Status
	if send != nil {
		waiting, m.pending = m.pending, nil
	}
	m.mu.Unlock()
	for _, s := range waiting {
		m.report(s)
	}
}

func (m *Manager) report(s Status) {
	m.mu.Lock()
	send := m.send
	m.mu.Unlock()
	if send != nil && send("ci_status", s) == nil {
		return
	}
	m.mu.Lock()
	m.pending = append(m.pending, s)
	if len(m.pending) > 50 {
		m.pending = m.pending[1:]
	}
	m.mu.Unlock()
}

// runtimeState checks the container runtime at most once a minute.
func (m *Manager) runtimeState(ctx context.Context) (engine, error) {
	m.mu.Lock()
	if !m.checkedAt.IsZero() && time.Since(m.checkedAt) < time.Minute {
		defer m.mu.Unlock()
		return m.engine, m.engineErr
	}
	m.mu.Unlock()
	e, err := m.detect(ctx)
	m.mu.Lock()
	m.engine, m.engineErr, m.checkedAt = e, err, time.Now()
	clean := err == nil && !m.cleanedOld && len(m.jobs) == 0
	m.cleanedOld = m.cleanedOld || clean
	m.mu.Unlock()
	if clean {
		m.removeOrphans(ctx, e)
	}
	return e, err
}

// removeOrphans deletes containers a previous agent process left behind.
func (m *Manager) removeOrphans(ctx context.Context, e engine) {
	out, err := sysexec.Command(ctx, e.path, "ps", "-aq", "--filter", "label="+label).Output()
	if err != nil {
		return
	}
	for _, id := range strings.Fields(string(out)) {
		m.logger.Info("removing a leftover CI container", "id", id)
		_ = sysexec.Command(ctx, e.path, "rm", "-f", id).Run()
	}
}

// budget is what CI may use here: the configured share, within what exists.
func (m *Manager) budget(e engine) (cpus, memoryMB int) {
	cpus, memoryMB = m.opts.CPUs, m.opts.MemoryMB
	if cpus <= 0 {
		cpus = max(1, e.cpus/2)
	}
	if memoryMB <= 0 {
		memoryMB = e.memoryMB / 2
	}
	return min(cpus, e.cpus), min(memoryMB, e.memoryMB)
}

// Capability is reported with every heartbeat; nil when CI is not allowed here.
func (m *Manager) Capability(ctx context.Context, arch string) *metrics.CICapability {
	if !m.opts.Enabled {
		return nil
	}
	e, err := m.runtimeState(ctx)
	c := &metrics.CICapability{Runtime: e.name, Rootless: e.rootless, Arch: "x64", MaxJobs: m.opts.MaxJobs, Running: m.Running()}
	if arch == "arm64" {
		c.Arch = "arm64"
	}
	if err != nil {
		c.Problem = err.Error()
		return c
	}
	c.CPUs, c.MemoryMB = m.budget(e)
	return c
}

// Running lists the runners this process holds.
func (m *Manager) Running() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	names := []string{}
	for n := range m.jobs {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

func (m *Manager) admit(e engine, req Request, cancel context.CancelCauseFunc) error {
	cpus, mem := m.budget(e)
	m.mu.Lock()
	defer m.mu.Unlock()
	usedCPU, usedMem := req.CPUs, req.MemoryMB
	for _, j := range m.jobs {
		usedCPU += j.req.CPUs
		usedMem += j.req.MemoryMB
	}
	switch {
	case m.closed:
		return errors.New("the agent is stopping")
	case m.jobs[req.Name] != nil:
		return errors.New("already running")
	case len(m.jobs) >= m.opts.MaxJobs:
		return errors.New("all job slots are in use")
	// Each on its own first: the sum of absurd numbers can wrap around.
	case req.CPUs > cpus || req.MemoryMB > mem || usedCPU > cpus || usedMem > mem:
		return fmt.Errorf("needs %d CPUs and %d MB, more than this device grants to CI", req.CPUs, req.MemoryMB)
	}
	m.jobs[req.Name] = &job{req: req, cancel: cancel}
	m.wg.Add(1)
	return nil
}

// Start accepts a runner and runs it in the background.
func (m *Manager) Start(ctx context.Context, req Request) {
	if !nameRE.MatchString(req.Name) {
		return
	}
	fail := func(err error) {
		m.logger.Warn("CI runner refused", "name", req.Name, "error", err)
		m.report(Status{Name: req.Name, State: "failed", Message: err.Error()})
	}
	switch {
	case !m.opts.Enabled:
		fail(errors.New("CI is not allowed on this device"))
		return
	case len(req.JITConfig) > 65536 || !jitRE.MatchString(req.JITConfig) || req.CPUs < 1 || req.MemoryMB < 512 || req.MaxMinutes < 1 || req.MaxMinutes > 360:
		fail(errors.New("invalid runner request"))
		return
	}
	e, err := m.runtimeState(ctx)
	if err != nil {
		fail(err)
		return
	}
	// The runner outlives the connection it was requested on.
	runCtx, cancel := context.WithCancelCause(context.Background())
	if err := m.admit(e, req, cancel); err != nil {
		cancel(nil)
		fail(err)
		return
	}
	go m.run(runCtx, cancel, e, req)
}

// runArgs is the whole isolation policy: no host paths, no runtime socket, no
// privileges, hard limits, and a lower priority than everything else.
func runArgs(o Options, e engine, req Request) []string {
	mem := strconv.Itoa(req.MemoryMB) + "m"
	shares := "512"
	if req.Primary {
		shares = "128"
	}
	args := []string{"run", "--rm", "--name", namePrefix + req.Name, "--label", label + "=1",
		"--cpus", strconv.Itoa(req.CPUs), "--memory", mem, "--memory-swap", mem,
		"--pids-limit", "4096", "--cpu-shares", shares}
	if !e.rootless {
		args = append(args, "--oom-score-adj", "500")
	}
	if !o.AllowSudo {
		args = append(args, "--cap-drop", "ALL", "--security-opt", "no-new-privileges")
	}
	// Only the name of the variable is on the command line, not the credential.
	return append(args, "--env", "ORBIT_JITCONFIG", "--entrypoint", "/bin/bash", o.Image, "-c", entrypoint)
}

func (m *Manager) run(ctx context.Context, cancel context.CancelCauseFunc, e engine, req Request) {
	defer m.wg.Done()
	defer cancel(nil)
	ctx, stopTimer := context.WithTimeoutCause(ctx, time.Duration(req.MaxMinutes)*time.Minute,
		fmt.Errorf("stopped after %d minutes", req.MaxMinutes))
	defer stopTimer()
	release := keepAwake()
	defer release()

	status := m.container(ctx, e, req)

	m.mu.Lock()
	delete(m.jobs, req.Name)
	m.mu.Unlock()
	m.report(status)
}

// pull refreshes the image once a day: GitHub stops accepting old runners.
func (m *Manager) pull(ctx context.Context, e engine, out func(string)) {
	m.mu.Lock()
	due := time.Since(m.pulledAt) > 24*time.Hour && strings.HasSuffix(m.opts.Image, ":latest")
	m.mu.Unlock()
	if !due {
		return
	}
	out("Updating the runner image " + m.opts.Image)
	if err := sysexec.Command(ctx, e.path, "pull", "--quiet", m.opts.Image).Run(); err != nil {
		out("The image could not be updated; using the local copy if there is one")
		return
	}
	m.mu.Lock()
	m.pulledAt = time.Now()
	m.mu.Unlock()
}

func (m *Manager) container(ctx context.Context, e engine, req Request) Status {
	lines := make(chan string, 256)
	logged := make(chan struct{})
	go func() { m.forward(req.Name, lines); close(logged) }()
	defer func() { close(lines); <-logged }()

	m.pull(ctx, e, func(s string) { lines <- s })

	pr, pw := io.Pipe()
	cmd := sysexec.Command(ctx, e.path, runArgs(m.opts, e, req)...)
	cmd.Env = append(os.Environ(), "ORBIT_JITCONFIG="+req.JITConfig)
	cmd.Stdout, cmd.Stderr = pw, pw
	// Killing the client does not stop the container, so remove it by name.
	remove := func() error {
		rctx, rcancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer rcancel()
		return sysexec.Command(rctx, e.path, "rm", "-f", namePrefix+req.Name).Run()
	}
	cmd.Cancel = func() error {
		err := remove()
		_ = cmd.Process.Kill()
		return err
	}
	// A helper process that keeps the output open must not hold up a stop.
	cmd.WaitDelay = 3 * time.Second

	last := ""
	scanned := make(chan struct{})
	go func() {
		defer close(scanned)
		r := bufio.NewReaderSize(pr, 64<<10)
		for {
			line, err := readLine(r, 4096)
			if line != "" {
				last = line
				lines <- line
			}
			if err != nil {
				return
			}
		}
	}()

	err := cmd.Start()
	if err == nil {
		m.logger.Info("CI runner started", "name", req.Name, "cpus", req.CPUs, "memory_mb", req.MemoryMB)
		m.report(Status{Name: req.Name, State: "running"})
		// ErrWaitDelay means the run succeeded but something kept the pipe.
		if err = cmd.Wait(); errors.Is(err, exec.ErrWaitDelay) {
			err = nil
		}
	}
	_ = pw.Close()
	<-scanned
	if ctx.Err() != nil {
		_ = remove()
		return Status{Name: req.Name, State: "failed", Message: context.Cause(ctx).Error()}
	}
	if err != nil {
		msg := err.Error()
		if last != "" {
			msg += ": " + last
		}
		return Status{Name: req.Name, State: "failed", Message: msg}
	}
	m.logger.Info("CI runner finished", "name", req.Name)
	return Status{Name: req.Name, State: "exited"}
}

// readLine returns the next line, cut to limit bytes.
func readLine(r *bufio.Reader, limit int) (string, error) {
	var b []byte
	for {
		chunk, more, err := r.ReadLine()
		if room := limit - len(b); room > 0 {
			b = append(b, chunk[:min(room, len(chunk))]...)
		}
		if err != nil || !more {
			return strings.ToValidUTF8(strings.TrimRight(string(b), "\r"), "?"), err
		}
	}
}

// forward sends output in batches, at most one a second or 200 lines. Lines
// written while disconnected are dropped; GitHub keeps the complete log.
func (m *Manager) forward(name string, lines <-chan string) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	var batch []string
	total := 0
	flush := func() {
		if len(batch) == 0 {
			return
		}
		m.mu.Lock()
		send := m.send
		m.mu.Unlock()
		if send != nil {
			_ = send("ci_log", LogBatch{Name: name, Lines: batch})
		}
		batch = nil
	}
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				flush()
				return
			}
			total++
			if total == maxLines {
				line = "Output truncated here. The complete log is on GitHub."
			}
			if total <= maxLines {
				batch = append(batch, line)
			}
			if len(batch) >= 200 {
				flush()
			}
		case <-t.C:
			flush()
		}
	}
}

// Cancel stops one runner.
func (m *Manager) Cancel(name string) {
	m.mu.Lock()
	j := m.jobs[name]
	m.mu.Unlock()
	if j != nil {
		j.cancel(errors.New("stopped by Orbit"))
	}
}

// Close stops every runner and waits for the containers to be gone.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	for _, j := range m.jobs {
		j.cancel(errors.New("the agent stopped"))
	}
	m.mu.Unlock()
	m.wg.Wait()
}
