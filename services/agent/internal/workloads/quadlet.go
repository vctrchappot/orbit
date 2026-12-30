package workloads

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

const labelKey = "orbit.workload"

// signalExit is how a program ends that does not handle the signal: 128 and its number.
var signalExit = map[string]int{"SIGINT": 130, "SIGQUIT": 131, "SIGHUP": 129, "SIGUSR1": 138, "SIGUSR2": 140}

func baseName(id string) string                 { return "orbit-" + id }
func containerName(id, container string) string { return baseName(id) + "-app-" + container }
func containerUnit(id, container string) string { return containerName(id, container) + ".service" }
func networkUnit(id string) string              { return baseName(id) + "-network.service" }
func volumeUnit(id, volume string) string       { return volumeName(id, volume) + "-volume.service" }
func volumeName(id, volume string) string       { return baseName(id) + "-data-" + volume }

// secretOwner is the workload whose secrets this one uses.
func (w Workload) secretOwner() string {
	if w.TrialOf != "" {
		return w.TrialOf
	}
	return w.ID
}

func secretName(id, secret string) string { return baseName(id) + "-secret-" + secret }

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
		// Without "isolate", networks of different workloads reach each other.
		base + ".network": header + "[Unit]\nDescription=Orbit network: " + w.Name + "\n\n[Network]\nNetworkName=" + base + "\nOptions=isolate=true\nLabel=" + labelKey + "=" + w.ID + "\n",
	}
	if w.TrialOf != "" {
		// A copy of real data must not send mail or talk to other servers.
		files[base+".network"] += "Internal=true\n"
	}
	for _, v := range w.volumes() {
		files[volumeName(w.ID, v)+".volume"] = header + "[Unit]\nDescription=Orbit data: " + w.Name + "\n\n[Volume]\nVolumeName=" + volumeName(w.ID, v) + "\nLabel=" + labelKey + "=" + w.ID + "\n"
	}
	for i, c := range w.Containers {
		files[containerName(w.ID, c.Name)+".container"] = header + containerFile(w, c, w.Containers[:i])
	}
	return files, nil
}

// containerFile describes one container. It starts after the ones before it in
// the list, such as an application after its database, but does not need them.
func containerFile(w Workload, c Container, before []Container) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	if w.Edited > 0 {
		line("# Settings of revision %d.", w.Edited)
	}
	line("[Unit]")
	line("Description=Orbit workload: %s", w.Name)
	for _, b := range before {
		line("After=%s", containerUnit(w.ID, b.Name))
	}
	// Five tries in an hour, then it counts as failed and a person has to look.
	line("StartLimitIntervalSec=3600")
	line("StartLimitBurst=5")
	line("")
	line("[Container]")
	line("ContainerName=%s", containerName(w.ID, c.Name))
	line("Image=%s", c.Image)
	line("Label=%s=%s", labelKey, w.ID)
	if len(c.Args) > 0 {
		line(`Exec="%s"`, strings.Join(c.Args, `" "`))
	}
	for _, k := range slices.Sorted(maps.Keys(c.Env)) {
		line(`Environment="%s=%s"`, k, c.Env[k])
	}
	for _, s := range c.Secrets {
		line("Secret=%s,type=env,target=%s", secretName(w.secretOwner(), s.Name), s.Env)
	}
	line("Network=%s.network", baseName(w.ID))
	line("NetworkAlias=%s", c.Name)
	for _, v := range c.Volumes {
		line("Volume=%s.volume:%s:U", volumeName(w.ID, v.Name), v.Path)
	}
	for _, p := range c.Ports {
		protocol := ""
		if p.Protocol == UDP {
			protocol = "/udp"
		}
		line("PublishPort=127.0.0.1:%d:%d%s", p.Host, p.Container, protocol)
	}
	// Port 80 without root, only inside the container's own network. Always, since
	// a port that nobody opened may still be for the other containers.
	line("Sysctl=net.ipv4.ip_unprivileged_port_start=0")
	if c.Root || c.User != 0 { // otherwise the image's own, which Start has checked
		line("User=%d", c.User)
		line("Group=%d", c.User)
	}
	line("ReadOnly=%t", !c.Writable)
	if c.Root {
		// Images that start as root often keep the scripts of their services there.
		line("Tmpfs=/run:rw,exec,nosuid,nodev,mode=755")
	} else {
		// Many programs that do not run as root want to leave a file there.
		line("Tmpfs=/run:rw,nosuid,nodev,mode=1777")
	}
	line("DropCapability=all")
	if c.Root {
		line("AddCapability=%s", strings.Join(RootCapabilities, " "))
	}
	line("NoNewPrivileges=true")
	line("Memory=%dm", c.MemoryMB)
	line("PidsLimit=%d", c.PIDs)
	line("StopTimeout=%d", c.StopSeconds)
	if c.StopSignal != "" {
		// Quadlet has no field of its own for it in Podman 5.0. The name is from a fixed list.
		line("PodmanArgs=--stop-signal=%s", c.StopSignal)
	}
	if len(c.Health.Command) > 0 {
		if c.Health.Exec {
			// None of the characters that are allowed means anything in JSON.
			line(`HealthCmd=["%s"]`, strings.Join(c.Health.Command, `","`))
		} else {
			line("HealthCmd=%s", strings.Join(c.Health.Command, " "))
		}
		line("HealthInterval=%ds", c.Health.IntervalSeconds)
		line("HealthTimeout=10s")
		line("HealthRetries=3")
		line("HealthStartPeriod=%ds", c.Health.StartSeconds)
		line("Notify=healthy")
	}
	line("")
	line("[Service]")
	line("CPUQuota=%d%%", int(c.CPUs*100))
	if c.Restart == RestartNever {
		line("Restart=no")
	} else {
		line("Restart=on-failure")
	}
	line("RestartSec=10")
	if n, ok := signalExit[c.StopSignal]; ok {
		line("SuccessExitStatus=143 %d", n)
	} else {
		line("SuccessExitStatus=143") // ended by the signal that asks it to
	}
	if w.TrialOf != "" && c.Restart != "" {
		// Nothing else would keep systemd from forgetting that it ended well.
		line("RemainAfterExit=yes")
	}
	line("TimeoutStartSec=%d", c.Health.StartSeconds+300)
	line("TimeoutStopSec=%d", c.StopSeconds+30)
	if w.Wanted == Running && w.TrialOf == "" {
		line("")
		line("[Install]")
		line("WantedBy=default.target")
	}
	return b.String()
}
