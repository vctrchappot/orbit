package workloads

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Template is data that fills in a specification. No code knows an application
// by name: a new one is a new file in templates/.
type Template struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	License     *License    `json:"license,omitempty"`
	Options     []Option    `json:"options"`
	Containers  []Container `json:"containers"`
	Access      []Way       `json:"access"`
}

// License has to be accepted by the person who installs the template.
type License struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// Option is one question. With Max it is a number, otherwise text that has to
// match Pattern. The answer goes to the first container.
type Option struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Help     string `json:"help,omitempty"`
	Required bool   `json:"required,omitempty"`
	Default  string `json:"default,omitempty"`
	Pattern  string `json:"pattern,omitempty"`
	Min      int    `json:"min,omitempty"`
	Max      int    `json:"max,omitempty"`
	Env      string `json:"env,omitempty"`
	// Memory makes the answer the memory limit of the container. Env then gets
	// what is left for the application after ReserveMB.
	Memory *struct {
		Env       string `json:"env"`
		ReserveMB int    `json:"reserve_mb"`
	} `json:"memory,omitempty"`
}

//go:embed templates/*.json
var templateFiles embed.FS

// Templates is the catalogue, in the order of the file names.
var Templates = loadTemplates()

func loadTemplates() []Template {
	files, err := templateFiles.ReadDir("templates")
	if err != nil {
		panic(err)
	}
	var out []Template
	for _, f := range files {
		raw, err := templateFiles.ReadFile("templates/" + f.Name())
		if err != nil {
			panic(err)
		}
		var t Template
		if err := json.Unmarshal(raw, &t); err != nil {
			panic(f.Name() + ": " + err.Error())
		}
		out = append(out, t)
	}
	return out
}

func FindTemplate(id string) (Template, bool) {
	i := slices.IndexFunc(Templates, func(t Template) bool { return t.ID == id })
	if i < 0 {
		return Template{}, false
	}
	return Templates[i], true
}

// Build answers the template's questions. usedHosts and usedPorts are the
// loopback and tailnet ports that other workloads of the device have.
func (t Template) Build(answers map[string]string, usedHosts map[int]bool, usedPorts map[Door]bool) ([]Container, []Access, error) {
	containers := make([]Container, len(t.Containers))
	for i, c := range t.Containers {
		c.Env, c.Ports = maps.Clone(c.Env), slices.Clone(c.Ports)
		if c.Env == nil {
			c.Env = map[string]string{}
		}
		containers[i] = c
	}
	for key := range answers {
		if !slices.ContainsFunc(t.Options, func(o Option) bool { return o.Key == key }) {
			return nil, nil, fmt.Errorf("%q is not an option of this template", key)
		}
	}
	first := &containers[0]
	for _, o := range t.Options {
		v, err := o.answer(answers[o.Key])
		if err != nil {
			return nil, nil, err
		}
		if v == "" {
			continue
		}
		if o.Memory != nil {
			first.MemoryMB, _ = strconv.Atoi(v)
			first.Env[o.Memory.Env] = strconv.Itoa(first.MemoryMB-o.Memory.ReserveMB) + "M"
		} else {
			first.Env[o.Env] = v
		}
	}
	access, err := Connect(containers, t.Access, usedHosts, usedPorts)
	return containers, access, err
}

// Way leads people to a port of a container.
type Way struct {
	Name          string `json:"name"`
	Container     string `json:"container"`
	ContainerPort int    `json:"container_port"`
	// Port is what people use. When it is taken, the next free one is.
	Port int `json:"port"`
	// Web is for ways in that a browser opens.
	Web bool `json:"web,omitempty"`
	// Protocol is udp, or empty for TCP.
	Protocol string `json:"protocol,omitempty"`
}

// protocol is how a specification writes what a person said.
func protocol(s string) string {
	if s == "tcp" {
		return ""
	}
	return s
}

// Ways is the other direction of Connect, for changing what is installed.
func Ways(containers []Container, access []Access) []Way {
	out := []Way{}
	for _, a := range access {
		for _, c := range containers {
			for _, p := range c.Ports {
				if p.Host == a.Host {
					out = append(out, Way{Name: a.Name, Container: c.Name, ContainerPort: p.Container, Port: a.Port, Web: a.Web, Protocol: a.Protocol})
				}
			}
		}
	}
	return out
}

// Connect gives every container port a free loopback port and finds the ways in
// that lead to them.
func Connect(containers []Container, ways []Way, usedHosts map[int]bool, usedPorts map[Door]bool) ([]Access, error) {
	next := PortMin
	for i := range containers {
		for j := range containers[i].Ports {
			for usedHosts[next] {
				next++
			}
			if next > PortMax {
				return nil, errors.New("this device has no free port left for workloads")
			}
			containers[i].Ports[j].Host = next
			containers[i].Ports[j].Protocol = protocol(containers[i].Ports[j].Protocol)
			next++
		}
	}
	access := []Access{}
	taken := maps.Clone(usedPorts)
	if taken == nil {
		taken = map[Door]bool{}
	}
	// Many programs use the same number for TCP and UDP and tell others only one,
	// so ways in that ask for the same number also get the same.
	moved := map[int]int{}
	free := func(asked int) int {
		if port, ok := moved[asked]; ok {
			return port
		}
		port := asked
		for slices.ContainsFunc(ways, func(w Way) bool { return w.Port == asked && taken[Door{port, protocol(w.Protocol)}] }) {
			port++
		}
		return port
	}
	for _, a := range ways {
		way := Access{Name: a.Name, Port: a.Port, Web: a.Web, Protocol: protocol(a.Protocol)}
		if way.Protocol != "" && way.Protocol != UDP {
			return nil, fmt.Errorf("the way in %q must use tcp or udp", a.Name)
		}
		if way.Web && way.Protocol == UDP {
			return nil, fmt.Errorf("the way in %q is for browsers, which need TCP", a.Name)
		}
		if strings.TrimSpace(a.Name) == "" || !plain(a.Name, 60) || !between(a.Port, 1024, 65535) {
			return nil, fmt.Errorf("the way in %q needs a name and a port from 1024 to 65535", a.Name)
		}
		way.Port = free(a.Port)
		for taken[way.Door()] { // the same number twice for one protocol
			way.Port++
		}
		if way.Port > 65535 {
			return nil, errors.New("this device has no free port left for " + a.Name)
		}
		if _, ok := moved[a.Port]; !ok {
			moved[a.Port] = way.Port
		}
		taken[way.Door()] = true
		for _, c := range containers {
			for _, p := range c.Ports {
				if c.Name == a.Container && p.Container == a.ContainerPort && p.Protocol == way.Protocol {
					way.Host = p.Host
				}
			}
		}
		if way.Host == 0 {
			return nil, fmt.Errorf("the way in %q leads to no port of a container", a.Name)
		}
		access = append(access, way)
	}
	return access, nil
}

func (o Option) answer(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		v = o.Default
	}
	if v == "" {
		if o.Required {
			return "", fmt.Errorf("%s: please fill this in", o.Label)
		}
		return "", nil
	}
	if o.Max > 0 {
		n, err := strconv.Atoi(v)
		if err != nil || !between(n, o.Min, o.Max) {
			return "", fmt.Errorf("%s: enter a number from %d to %d", o.Label, o.Min, o.Max)
		}
		return strconv.Itoa(n), nil
	}
	// "Ann, Ben" is what people write.
	v = strings.ReplaceAll(v, ", ", ",")
	if ok, err := regexp.MatchString(o.Pattern, v); err != nil || !ok {
		return "", fmt.Errorf("%s: this is not a valid answer (%s)", o.Label, o.Help)
	}
	return v, nil
}
