package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/config"
	"github.com/vctr/compute-hub/services/agent/internal/workloads"
)

const workloadsUsage = `usage: compute-hub-agent workloads setup --token <setup token> [--memory <MB>] [--allow-own-images]
       compute-hub-agent workloads remove [--delete-data]`

// cmdWorkloads sets up or removes the account that runs containers. A person
// runs it and grants administrator rights for this one run.
func cmdWorkloads(args []string) error {
	if len(args) == 0 {
		return errors.New(workloadsUsage)
	}
	if runtime.GOOS != "linux" {
		return errors.New("workloads run on Linux devices only for now")
	}
	say := func(line string) { fmt.Println("  " + line) }
	switch args[0] {
	case "setup":
		return workloadsSetup(args[1:])
	case "remove":
		return workloadsRemove(args[1:])
	// The two steps with administrator rights, started by the ones above.
	case "root-setup":
		var in workloads.Install
		if err := json.NewDecoder(os.Stdin).Decode(&in); err != nil {
			return errors.New("the setup data is malformed")
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		return workloads.Setup(in, exe, say)
	case "root-remove":
		return workloads.Remove(len(args) > 1 && args[1] == "--delete-data", say)
	}
	return errors.New(workloadsUsage)
}

func asRoot(stdin []byte, args ...string) error {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return err
	}
	cmd := elevated(exe, append([]string{"workloads"}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(stdin), os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return errors.New("the step with administrator rights did not finish; see above")
	}
	return nil
}

func notRoot() error {
	if os.Getuid() == 0 {
		return errors.New("run this as the user of the Orbit agent, without sudo; it asks for administrator rights itself")
	}
	return nil
}

func workloadsSetup(args []string) error {
	fs := flag.NewFlagSet("workloads setup", flag.ContinueOnError)
	configPath := fs.String("config", config.DefaultPath(), "Path to agent config")
	token := fs.String("token", "", "Setup token from Orbit; not needed to change an existing setup")
	memory := fs.Int("memory", 0, "Memory in MB for all workloads together (0 = as it is, at first all but 2 GB)")
	own := fs.Bool("allow-own-images", false, "Also run images that do not come with Orbit; =false takes it back")
	server := fs.String("server", "", "Address of Orbit for the workload account (default: the same as this agent)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	if err := errors.Join(notRoot(), workloads.Preflight()); err != nil {
		return err
	}
	if *server == "" {
		*server = cfg.ServerURL
	}
	fmt.Println("This creates a locked account for containers on this device and limits what it can use.")
	fmt.Println("That needs administrator rights once. The Orbit agent itself keeps running without them.")
	// Asked for first, so that the token is not used up when the answer is no.
	ask := exec.Command("sudo", "-v")
	ask.Stdin, ask.Stdout, ask.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := ask.Run(); err != nil {
		return errors.New("nothing was changed")
	}

	in := workloads.Install{MemoryMB: *memory, ServerURL: *server}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "allow-own-images" {
			in.OwnImages = own
		}
	})
	if *token != "" {
		var res struct {
			AgentToken string `json:"agent_token"`
		}
		if err := serverCall(cfg, http.MethodPost, "/workloads/enroll", map[string]string{"token": strings.TrimSpace(*token)}, &res); err != nil {
			return err
		}
		raw, err := json.MarshalIndent(config.Config{
			ServerURL: *server, DeviceID: cfg.DeviceID, DeviceName: cfg.DeviceName, AgentToken: res.AgentToken,
			HeartbeatIntervalSeconds: cfg.HeartbeatIntervalSeconds, WorkloadAgent: true,
			AllowSelfUpdate: cfg.AllowSelfUpdate, UpdatePublicKey: cfg.UpdatePublicKey,
		}, "", "  ")
		if err != nil {
			return err
		}
		in.Config = string(raw) + "\n"
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	if err := asRoot(raw, "root-setup"); err != nil {
		if *token != "" {
			fmt.Println("The setup token is used up. Create a new one in Orbit before you try again.")
		}
		return err
	}
	if err := allowWorkloads(*configPath, true); err != nil {
		return err
	}
	fmt.Println("Done. Orbit shows this device as ready for workloads in a moment.")
	return nil
}

func workloadsRemove(args []string) error {
	fs := flag.NewFlagSet("workloads remove", flag.ContinueOnError)
	configPath := fs.String("config", config.DefaultPath(), "Path to agent config")
	deleteData := fs.Bool("delete-data", false, "Also delete the data of all workloads, such as game worlds, for good")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	if err := notRoot(); err != nil {
		return err
	}
	step := []string{"root-remove"}
	if *deleteData {
		step = append(step, "--delete-data")
	}
	if err := asRoot(nil, step...); err != nil {
		return err
	}
	// The rest is tidying up in Orbit and must not hide that the account is gone.
	if err := serverCall(cfg, http.MethodPost, "/workloads/removed", nil, nil); err != nil {
		fmt.Println("Orbit could not be told; take the account's access away on the device's page there:", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := workloads.NewTailnet().Sync(ctx, nil); err != nil {
		fmt.Println("Check for open ports with \"tailscale serve status\":", err)
	}
	err = allowWorkloads(*configPath, false)
	for _, path := range []string{udpPath(*configPath), homePath(*configPath)} {
		if gone := os.Remove(path); !errors.Is(gone, os.ErrNotExist) {
			err = errors.Join(err, gone)
		}
	}
	return err
}

// udpPath is where the management agent remembers the open UDP ports.
func udpPath(configPath string) string { return configPath + ".udp.json" }

// homePath is where it remembers those that are open beyond the tailnet.
func homePath(configPath string) string { return configPath + ".home.json" }

// allowWorkloads saves the owner's permission and restarts the management agent
// so that it counts.
func allowWorkloads(configPath string, allow bool) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	if cfg.AllowWorkloads == allow {
		return nil
	}
	cfg.AllowWorkloads = allow
	if err := config.Save(configPath, cfg); err != nil {
		return err
	}
	if err := exec.Command("systemctl", "--user", "try-restart", "compute-hub-agent.service").Run(); err != nil {
		fmt.Println("Restart the Orbit agent for the change to take effect.")
	}
	return nil
}
