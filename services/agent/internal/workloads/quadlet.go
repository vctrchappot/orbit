package workloads

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

const labelKey = "orbit.workload"

func baseName(id string) string                 { return "orbit-" + id }
func containerName(id, container string) string { return baseName(id) + "-app-" + container }
func containerUnit(id, container string) string { return containerName(id, container) + ".service" }
func networkUnit(id string) string              { return baseName(id) + "-network.service" }
func volumeUnit(id, volume string) string       { return volumeName(id, volume) + "-volume.service" }
func volumeName(id, volume string) string       { return baseName(id) + "-data-" + volume }

// units are the services that run the containers.
func (w Workload) units() (out []string) {
	for _, c := range w.Containers {
		out = append(out, containerUnit(w.ID, c.Name))
	}
	return out
}

func (w Workload) volumes() []string {
	names := map[string]bool{}
	for _, c := range w.Containers {
		for _, v := range c.Volumes {
			names[v.Name] = true
		}
	}
	return slices.Sorted(maps.Keys(names))
}

// Files turns a valid workload into Quadlet files by name. Every line comes
// from here; the specification only fills in single, checked values.
func Files(w Workload) (map[string]string, error) {
	if err := w.Validate(); err != nil {
		return nil, err
	}
	const header = "# Written by Orbit. Changes are overwritten.\n"
	base := baseName(w.ID)
	files := map[string]string{
		base + ".network": header + "[Unit]\nDescription=Orbit network: " + w.Name + "\n\n[Network]\nNetworkName=" + base + "\nLabel=" + labelKey + "=" + w.ID + "\n",
	}
	for _, v := range w.volumes() {
		files[volumeName(w.ID, v)+".volume"] = header + "[Unit]\nDescription=Orbit data: " + w.Name + "\n\n[Volume]\nVolumeName=" + volumeName(w.ID, v) + "\nLabel=" + labelKey + "=" + w.ID + "\n"
	}
	for _, c := range w.Containers {
		files[containerName(w.ID, c.Name)+".container"] = header + containerFile(w, c)
	}
	return files, nil
}

func containerFile(w Workload, c Container) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	line("[Unit]")
	line("Description=Orbit workload: %s", w.Name)
	// Five tries in an hour, then it counts as failed and a person has to look.
	line("StartLimitIntervalSec=3600")
	line("StartLimitBurst=5")
	line("")
	line("[Container]")
	line("ContainerName=%s", containerName(w.ID, c.Name))
	line("Image=%s", c.Image)
	line("Label=%s=%s", labelKey, w.ID)
	if len(c.Args) > 0 {
		line("Exec=%s", strings.Join(c.Args, " "))
	}
	for _, k := range slices.Sorted(maps.Keys(c.Env)) {
		line(`Environment="%s=%s"`, k, c.Env[k])
	}
	line("Network=%s.network", baseName(w.ID))
	line("NetworkAlias=%s", c.Name)
	for _, v := range c.Volumes {
		line("Volume=%s.volume:%s:U", volumeName(w.ID, v.Name), v.Path)
	}
	for _, p := range c.Ports {
		line("PublishPort=127.0.0.1:%d:%d", p.Host, p.Container)
	}
	line("User=%d", c.User)
	line("Group=%d", c.User)
	line("ReadOnly=true")
	line("DropCapability=all")
	line("NoNewPrivileges=true")
	line("Memory=%dm", c.MemoryMB)
	line("PidsLimit=%d", c.PIDs)
	line("StopTimeout=%d", c.StopSeconds)
	line("HealthCmd=%s", strings.Join(c.Health.Command, " "))
	line("HealthInterval=%ds", c.Health.IntervalSeconds)
	line("HealthTimeout=10s")
	line("HealthRetries=3")
	line("HealthStartPeriod=%ds", c.Health.StartSeconds)
	line("Notify=healthy")
	line("")
	line("[Service]")
	line("CPUQuota=%d%%", int(c.CPUs*100))
	line("Restart=on-failure")
	line("RestartSec=10")
	line("SuccessExitStatus=143") // ended by the signal that asks it to
	line("TimeoutStartSec=%d", c.Health.StartSeconds+300)
	line("TimeoutStopSec=%d", c.StopSeconds+30)
	if w.Wanted == Running {
		line("")
		line("[Install]")
		line("WantedBy=default.target")
	}
	return b.String()
}
