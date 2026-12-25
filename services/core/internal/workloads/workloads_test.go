package workloads

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// Both programs have to check with the same rules.
func TestAgentHasTheSameRules(t *testing.T) {
	mine, err := os.ReadFile("spec.go")
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := os.ReadFile("../../../agent/internal/workloads/spec.go")
	if err != nil {
		t.Skip("the agent is not part of this checkout")
	}
	if !bytes.Equal(bytes.ReplaceAll(mine, []byte("\r"), nil), bytes.ReplaceAll(theirs, []byte("\r"), nil)) {
		t.Fatal("services/core and services/agent have different internal/workloads/spec.go; copy one over the other")
	}
}

func build(t *testing.T, answers map[string]string, hosts, ports map[int]bool) Workload {
	t.Helper()
	tpl, ok := FindTemplate("minecraft")
	if !ok {
		t.Fatal("no Minecraft template")
	}
	containers, _, err := tpl.Build(answers, hosts, ports)
	if err != nil {
		t.Fatal(err)
	}
	return Workload{ID: "wl_0123456789ab", Name: "Minecraft", Revision: 1, Wanted: Running, Containers: containers}
}

func TestEveryTemplateIsValid(t *testing.T) {
	for _, tpl := range Templates {
		answers := map[string]string{}
		for _, o := range tpl.Options {
			if o.Required {
				answers[o.Key] = "Example_1"
			}
			if o.Env == "" && o.Memory == nil {
				t.Errorf("%s: the option %s does nothing", tpl.ID, o.Key)
			}
			if o.Max == 0 && o.Pattern == "" {
				t.Errorf("%s: the option %s accepts anything", tpl.ID, o.Key)
			}
		}
		containers, access, err := tpl.Build(answers, nil, nil)
		if err != nil {
			t.Fatal(tpl.ID, err)
		}
		if (Workload{Containers: containers}).Own() {
			t.Errorf("%s: its image is missing in ShippedImages, so devices would refuse it", tpl.ID)
		}
		for _, c := range containers {
			if c.User == 0 || c.Root || c.Writable || len(c.Health.Command) == 0 {
				t.Errorf("%s: %s needs a fixed user, a read-only system and a health check", tpl.ID, c.Name)
			}
		}
		if err := (Workload{ID: "wl_0123456789ab", Name: tpl.Name, Revision: 1, Wanted: Running, Containers: containers}).Validate(); err != nil {
			t.Error(tpl.ID, err)
		}
		for _, a := range access {
			if a.Host < PortMin || a.Port < 1024 {
				t.Errorf("%s: the way in %q leads nowhere: %+v", tpl.ID, a.Name, a)
			}
		}
	}
}

func TestBuildAnswersAndPorts(t *testing.T) {
	tpl, _ := FindTemplate("minecraft")
	hosts, ports := map[int]bool{PortMin: true}, map[int]bool{25565: true}
	containers, access, err := tpl.Build(map[string]string{"players": "Ann_1, Ben", "memory_mb": "4096"}, hosts, ports)
	if err != nil {
		t.Fatal(err)
	}
	c := containers[0]
	if c.Env["WHITELIST"] != "Ann_1,Ben" || c.Env["MEMORY"] != "3072M" || c.MemoryMB != 4096 || c.Env["MAX_PLAYERS"] != "5" {
		t.Fatalf("%+v", c)
	}
	if _, set := c.Env["OPS"]; set {
		t.Fatal("an option without an answer must not be set")
	}
	if c.Ports[0].Host != PortMin+1 || access[0].Port != 25566 || access[0].Host != PortMin+1 {
		t.Fatalf("ports collide: %+v %+v", c.Ports, access)
	}
	if tpl.Containers[0].Ports[0].Host != 0 || tpl.Containers[0].Env["WHITELIST"] != "" {
		t.Fatal("building changed the template")
	}
	for name, answers := range map[string]map[string]string{
		"missing":        {},
		"unknown option": {"players": "Ann", "image": "x"},
		"line break":     {"players": "Ann\nExecStart=sh"},
		"too many":       {"players": "Ann", "max_players": "51"},
		"not a number":   {"players": "Ann", "memory_mb": "4096m"},
	} {
		if _, _, err := tpl.Build(answers, nil, nil); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestValidateRefuses(t *testing.T) {
	good := build(t, map[string]string{"players": "Ann"}, nil, nil)
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	digest := "@sha256:" + strings.Repeat("a", 64)
	for name, change := range map[string]func(*Workload, *Container){
		"path as id":           func(w *Workload, _ *Container) { w.ID = "wl_../../etc" },
		"line break in name":   func(w *Workload, _ *Container) { w.Name = "a\n[Service]" },
		"specifier in name":    func(w *Workload, _ *Container) { w.Name = "%h" },
		"unknown state":        func(w *Workload, _ *Container) { w.Wanted = "privileged" },
		"no container":         func(w *Workload, _ *Container) { w.Containers = nil },
		"same container":       func(w *Workload, c *Container) { w.Containers = append(w.Containers, *c) },
		"image without digest": func(_ *Workload, c *Container) { c.Image = "docker.io/itzg/minecraft-server:latest" },
		"image without host":   func(_ *Workload, c *Container) { c.Image = "minecraft" + digest },
		"local image":          func(_ *Workload, c *Container) { c.Image = "localhost/x" + digest },
		"image from a file":    func(_ *Workload, c *Container) { c.Image = "dir:/etc" + digest },
		"negative user":        func(_ *Workload, c *Container) { c.User = -1 },
		"huge user":            func(_ *Workload, c *Container) { c.User = 65536 },
		"root and a user":      func(_ *Workload, c *Container) { c.Root = true },
		"no memory limit":      func(_ *Workload, c *Container) { c.MemoryMB = 0 },
		"no CPU limit":         func(_ *Workload, c *Container) { c.CPUs = 0 },
		"no process limit":     func(_ *Workload, c *Container) { c.PIDs = 0 },
		"check without times":  func(_ *Workload, c *Container) { c.Health.IntervalSeconds = 0 },
		"shell in the check":   func(_ *Workload, c *Container) { c.Health.Command = []string{"sh", "-c", "a; b"} },
		"quote in argument":    func(_ *Workload, c *Container) { c.Args = []string{`a" --privileged "`} },
		"second command":       func(_ *Workload, c *Container) { c.Args = []string{";", "/bin/sh"} },
		"line in argument":     func(_ *Workload, c *Container) { c.Args = []string{"a\nPodmanArgs=--privileged"} },
		"secret with options":  func(_ *Workload, c *Container) { c.Secrets = []SecretRef{{"A", "x,type=mount"}} },
		"secret name escapes":  func(_ *Workload, c *Container) { c.Secrets = []SecretRef{{"A,uid=0", "x"}} },
		"secret and setting":   func(_ *Workload, c *Container) { c.Secrets = []SecretRef{{"TYPE", "x"}} },
		"secret set twice":     func(_ *Workload, c *Container) { c.Secrets = []SecretRef{{"A", "x"}, {"A", "y"}} },
		"quote in setting":     func(_ *Workload, c *Container) { c.Env["A"] = `x" --privileged "` },
		"variable in setting":  func(_ *Workload, c *Container) { c.Env["A"] = "$HOME" },
		"line in setting":      func(_ *Workload, c *Container) { c.Env["A"] = "x\nPodmanArgs=--privileged" },
		"bad setting name":     func(_ *Workload, c *Container) { c.Env["A B"] = "x" },
		"folder of the host":   func(_ *Workload, c *Container) { c.Volumes = []Volume{{"/etc", "/data"}} },
		"volume over /proc":    func(_ *Workload, c *Container) { c.Volumes = []Volume{{"data", "/proc/x"}} },
		"volume over /etc":     func(_ *Workload, c *Container) { c.Volumes = []Volume{{"data", "/etc"}} },
		"volume with ..":       func(_ *Workload, c *Container) { c.Volumes = []Volume{{"data", "/data/../etc"}} },
		"volume with options":  func(_ *Workload, c *Container) { c.Volumes = []Volume{{"data", "/data:exec"}} },
		"port of core":         func(_ *Workload, c *Container) { c.Ports = []Port{{80, 8080}} },
		"same port":            func(_ *Workload, c *Container) { c.Ports = []Port{{80, PortMin}, {81, PortMin}} },
	} {
		w := build(t, map[string]string{"players": "Ann"}, nil, nil)
		change(&w, &w.Containers[0])
		if w.Validate() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
