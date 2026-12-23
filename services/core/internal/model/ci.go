package model

import "time"

// CICapability is what an agent with --allow-ci offers. The limits are set on
// the device and enforced there; the server only schedules within them.
type CICapability struct {
	Runtime  string   `json:"runtime"` // "docker" | "podman"
	Rootless bool     `json:"rootless"`
	Arch     string   `json:"arch"` // "x64" | "arm64"
	CPUs     int      `json:"cpus"`
	MemoryMB int      `json:"memory_mb"`
	MaxJobs  int      `json:"max_jobs"`
	Running  []string `json:"running,omitempty"`
	// Problem explains why jobs cannot run although CI is allowed.
	Problem string `json:"problem,omitempty"`
}

type CIJob struct {
	ID         int64     `json:"id"`
	Repo       string    `json:"repo"`
	RunID      int64     `json:"run_id"`
	Name       string    `json:"name"`
	Workflow   string    `json:"workflow"`
	Branch     string    `json:"branch"`
	URL        string    `json:"url"`
	Labels     []string  `json:"labels"`
	Status     string    `json:"status"` // "queued" | "in_progress" | "completed"
	Conclusion string    `json:"conclusion,omitempty"`
	RunnerName string    `json:"runner_name,omitempty"`
	Note       string    `json:"note,omitempty"` // why it is still waiting
	QueuedAt   time.Time `json:"queued_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// CIRunner is one short-lived runner container: it takes exactly one job.
type CIRunner struct {
	Name       string     `json:"name"`
	DeviceID   string     `json:"device_id"`
	GitHubID   int64      `json:"-"`
	Repo       string     `json:"repo"`
	Labels     []string   `json:"labels"`
	CPUs       int        `json:"cpus"`
	MemoryMB   int        `json:"memory_mb"`
	Status     string     `json:"status"` // "starting" | "running" | "done" | "failed"
	Message    string     `json:"message,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

func (r CIRunner) Active() bool { return r.Status == "starting" || r.Status == "running" }
