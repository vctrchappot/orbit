package services

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/sysexec"
)

const maxContainers = 50

// ParseDockerPS parses `docker ps -a --no-trunc --format '{{json .}}'` output.
func ParseDockerPS(out string) []Container {
	list := []Container{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var row struct {
			ID     string `json:"ID"`
			Names  string `json:"Names"`
			Image  string `json:"Image"`
			State  string `json:"State"`
			Status string `json:"Status"`
		}
		if err := json.Unmarshal([]byte(line), &row); err != nil || !containerIDRe.MatchString(row.ID) {
			continue
		}
		state := strings.ToLower(row.State)
		if state == "" {
			// Very old engines omit State; derive it from the human status.
			if strings.HasPrefix(row.Status, "Up") {
				state = "running"
			} else {
				state = "exited"
			}
		}
		list = append(list, Container{
			ID:     row.ID,
			Name:   strings.TrimPrefix(strings.Split(row.Names, ",")[0], "/"),
			Image:  row.Image,
			State:  state,
			Status: row.Status,
		})
		if len(list) >= maxContainers {
			break
		}
	}
	return list
}

// ClassifyDockerError maps a docker CLI error to an honest status + hint.
func ClassifyDockerError(msg string) (status, detail string) {
	m := strings.ToLower(msg)
	switch {
	case strings.Contains(m, "permission denied"):
		return StatusUnknown, "No permission to talk to the Docker engine as this user (add the user to the 'docker' group or use Docker Desktop)"
	case strings.Contains(m, "cannot connect"), strings.Contains(m, "is the docker daemon running"),
		strings.Contains(m, "error during connect"), strings.Contains(m, "no such file or directory"),
		strings.Contains(m, "the system cannot find the file specified"), strings.Contains(m, "pipe"):
		return StatusStopped, "Docker CLI is installed but the engine isn't running"
	case strings.Contains(m, "timed out"):
		return StatusUnknown, "Docker engine did not respond in time"
	}
	return StatusUnknown, "Docker engine error: " + msg
}

func (p *Prober) probeDocker(ctx context.Context) Service {
	s := Service{ID: "docker", Name: "Docker Engine"}
	exe, ok := sysexec.FindExe("docker")
	if !ok {
		s.Status = StatusNotInstalled
		return s
	}
	ver, err := sysexec.Output(ctx, 5*time.Second, exe, "version", "--format", "{{.Server.Version}}")
	if err != nil || ver == "" {
		msg := "no server version reported"
		if err != nil {
			msg = err.Error()
		}
		s.Status, s.Detail = ClassifyDockerError(msg)
		return s
	}
	s.Status = StatusRunning
	s.Version = ver
	if out, err := sysexec.Output(ctx, 5*time.Second, exe, "ps", "-a", "--no-trunc", "--format", "{{json .}}"); err == nil {
		s.Containers = ParseDockerPS(out)
		running := 0
		for _, c := range s.Containers {
			if c.State == "running" {
				running++
			}
		}
		s.Detail = fmt.Sprintf("%d of %d containers running", running, len(s.Containers))
	}
	if p.allowControl {
		s.Controls = []string{CtlStart, CtlStop, CtlRestart}
		s.ControlNote = "Containers can be started, stopped and restarted. Images, volumes and exec are never exposed."
	} else {
		s.ControlNote = "Read-only. Start the agent with --allow-service-control to manage containers."
	}
	return s
}

func (p *Prober) dockerLifecycle(ctx context.Context, actionType, target string) (string, string) {
	exe, ok := sysexec.FindExe("docker")
	if !ok {
		return "unsupported", "Docker is not installed on this device"
	}
	out, err := sysexec.Output(ctx, 8*time.Second, exe, "ps", "-a", "--no-trunc", "--format", "{{json .}}")
	if err != nil {
		_, detail := ClassifyDockerError(err.Error())
		return "failed", detail
	}
	var c *Container
	for _, x := range ParseDockerPS(out) {
		if x.ID == target || (len(target) >= 12 && strings.HasPrefix(x.ID, target)) {
			x := x
			c = &x
			break
		}
	}
	if c == nil {
		return "failed", "Container " + short(target) + " was not found on this device"
	}
	op := verb(actionType)
	if _, err := sysexec.Output(ctx, 90*time.Second, exe, op, c.ID); err != nil {
		return "failed", "docker " + op + " " + c.Name + " failed: " + err.Error()
	}
	running, err := sysexec.Output(ctx, 8*time.Second, exe, "inspect", "--format", "{{.State.Running}}", c.ID)
	if err != nil {
		return "failed", "docker " + op + " ran but the result could not be verified: " + err.Error()
	}
	want := op != CtlStop
	if (running == "true") != want {
		return "failed", "docker " + op + " " + c.Name + " ran but the container is " + map[bool]string{true: "running", false: "not running"}[running == "true"]
	}
	past := map[string]string{CtlStart: "Started", CtlStop: "Stopped", CtlRestart: "Restarted"}[op]
	return "succeeded", past + " container " + c.Name
}

func short(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
