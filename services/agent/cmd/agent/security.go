package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"strings"
	"time"

	"github.com/vctr/compute-hub/services/agent/internal/client"
	"github.com/vctr/compute-hub/services/agent/internal/config"
	"github.com/vctr/compute-hub/services/agent/internal/helper"
	"github.com/vctr/compute-hub/services/agent/internal/update"
)

// Exit codes of "orbit-helper once".
const (
	helperUndone  = 3
	helperRefused = 4
)

// serverCall talks to the control plane with the agent's own token.
func serverCall(cfg config.Config, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, cfg.ServerURL+"/api/v1/agent"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.AgentToken)
	req.Header.Set("Content-Type", "application/json")
	c := &http.Client{Timeout: 90 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	if res.StatusCode >= 300 {
		var e struct {
			Error struct{ Message string }
		}
		if json.Unmarshal(raw, &e) == nil && e.Error.Message != "" {
			return errors.New(e.Error.Message)
		}
		return fmt.Errorf("Orbit answered %d", res.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// fetchHelper downloads the helper into a private directory and verifies it
// against the release key that this device trusts.
func fetchHelper(cfg config.Config) (path string, cleanup func(), err error) {
	pub, err := update.ParsePublicKey(cfg.UpdatePublicKey)
	if err != nil {
		return "", nil, errors.New("this device has no release key to verify the helper with; set it with: compute-hub-agent configure --update-key=<key>")
	}
	dir, err := os.MkdirTemp("", "orbit-helper-")
	if err != nil {
		return "", nil, err
	}
	cleanup = func() { _ = os.RemoveAll(dir) }
	path, version, err := update.FetchHelper(context.Background(), update.HTTPSource{ServerURL: cfg.ServerURL, Token: cfg.AgentToken, Helper: true}, pub, runtime.GOOS, runtime.GOARCH, client.AgentVersion, dir)
	if err != nil {
		cleanup()
		return "", nil, err
	}
	fmt.Printf("Downloaded the helper %s; its signature is valid.\n", version)
	return path, cleanup, nil
}

func serverKey(cfg config.Config) (string, error) {
	var v struct {
		ServerKey string `json:"server_key"`
	}
	if err := serverCall(cfg, http.MethodGet, "/security", nil, &v); err != nil {
		return "", err
	}
	_, err := helper.ParseKey(v.ServerKey)
	return v.ServerKey, err
}

// windowsArg quotes one argument the way Windows programs take their command
// line apart, so that it always stays one argument.
func windowsArg(a string) string {
	var b strings.Builder
	b.WriteByte('"')
	slashes := 0
	for _, r := range a {
		if r == '\\' {
			slashes++
			continue
		}
		if r == '"' {
			slashes = 2*slashes + 1
		}
		b.WriteString(strings.Repeat(`\`, slashes))
		slashes = 0
		b.WriteRune(r)
	}
	b.WriteString(strings.Repeat(`\`, 2*slashes))
	b.WriteByte('"')
	return b.String()
}

// elevated starts the helper with administrator rights. The person at the
// device grants them: with their password for sudo, or in the Windows dialog.
func elevated(program string, args ...string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		quoted := make([]string, len(args))
		for i, a := range args {
			quoted[i] = "'" + strings.ReplaceAll(windowsArg(a), "'", "''") + "'"
		}
		script := "$p=Start-Process -FilePath '" + strings.ReplaceAll(program, "'", "''") + "' -ArgumentList " + strings.Join(quoted, ",") + " -Verb RunAs -Wait -PassThru; exit $p.ExitCode"
		return exec.Command("powershell.exe", "-NoProfile", "-Command", script)
	}
	return exec.Command("sudo", append([]string{"--", program}, args...)...)
}

// cmdHelper installs or removes the optional privileged helper.
func cmdHelper(args []string) error {
	usage := "usage: compute-hub-agent helper <setup|remove> [--allow ssh,firewall] [--allow-weaken]"
	if len(args) == 0 || (args[0] != "setup" && args[0] != "remove") {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("helper", flag.ContinueOnError)
	configPath := fs.String("config", config.DefaultPath(), "Path to agent config")
	allow := fs.String("allow", "", "What may be changed: ssh, firewall (default: both)")
	weaken := fs.Bool("allow-weaken", false, "Also allow changes that lower the protection")
	purge := fs.Bool("purge", false, "With remove: also delete backups and the log")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	var cmd *exec.Cmd
	if args[0] == "remove" {
		if _, err := os.Stat(helper.Program()); err != nil {
			return errors.New("the helper is not installed on this device")
		}
		cmd = elevated(helper.Program(), "uninstall")
		if *purge {
			cmd = elevated(helper.Program(), "uninstall", "--purge")
		}
	} else {
		key, err := serverKey(cfg)
		if err != nil {
			return err
		}
		program, cleanup, err := fetchHelper(cfg)
		if err != nil {
			return err
		}
		defer cleanup()
		me, err := user.Current()
		if err != nil {
			return err
		}
		install := []string{"install", "--user", me.Username, "--device", cfg.DeviceID, "--server-key", key}
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "allow":
				install = append(install, "--allow", *allow)
			case "allow-weaken":
				install = append(install, fmt.Sprintf("--allow-weaken=%v", *weaken))
			}
		})
		fmt.Println("The helper needs administrator rights. The Orbit agent itself keeps running without them.")
		cmd = elevated(program, install...)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return errors.New("the helper was not changed")
	}
	return nil
}

// cmdSecurity applies one approved change by hand, for devices without the helper.
func cmdSecurity(args []string) error {
	if len(args) < 2 || args[0] != "apply" {
		return errors.New("usage: compute-hub-agent security apply <change id>")
	}
	fs := flag.NewFlagSet("security apply", flag.ContinueOnError)
	configPath := fs.String("config", config.DefaultPath(), "Path to agent config")
	if err := fs.Parse(args[2:]); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return errors.New("applying by hand works on Linux and macOS; on Windows install the helper with: compute-hub-agent helper setup")
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	id := url.PathEscape(args[1])
	key, err := serverKey(cfg)
	if err != nil {
		return err
	}
	program, cleanup, err := fetchHelper(cfg)
	if err != nil {
		return err
	}
	defer cleanup()
	// Asked for last: the signed change is valid for five minutes.
	var signed struct {
		Envelope helper.Envelope `json:"envelope"`
	}
	if err := serverCall(cfg, http.MethodPost, "/security/changes/"+id+"/claim", map[string]any{}, &signed); err != nil {
		return err
	}
	raw, err := json.Marshal(signed.Envelope)
	if err != nil {
		return err
	}
	report := func(state, message string) (string, error) {
		var res struct {
			Verified bool   `json:"verified"`
			Message  string `json:"message"`
		}
		err := serverCall(cfg, http.MethodPost, "/security/changes/"+id+"/result", map[string]any{"state": state, "message": message}, &res)
		if err == nil && state == "applied" && !res.Verified {
			err = errors.New(res.Message)
		}
		return res.Message, err
	}

	cmd := elevated(program, "once", "--device", cfg.DeviceID, "--server-key", key, "--change", base64.StdEncoding.EncodeToString(raw))
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = os.Stderr
	fmt.Println("Changing this needs administrator rights. The Orbit agent itself keeps running without them.")
	if err := cmd.Start(); err != nil {
		return err
	}
	lines := bufio.NewScanner(out)
	for lines.Scan() {
		if lines.Text() != "ORBIT-APPLIED" {
			fmt.Println(lines.Text())
			continue
		}
		answer := "undo"
		fmt.Println("\nApplied for now. Checking that this device can still be reached …")
		message, err := report("applied", "")
		if err == nil {
			err = client.Reach(context.Background(), cfg.ServerURL)
		}
		if err != nil {
			fmt.Println("The check failed:", err)
		} else {
			fmt.Println(message)
			answer = "ask"
		}
		// The helper asks the person, see cmdOnce there.
		fmt.Fprintln(in, answer)
		_ = in.Close()
	}
	err = cmd.Wait()
	var exit *exec.ExitError
	switch {
	case err == nil:
		_, err = report("kept", "")
		return err
	case errors.As(err, &exit) && exit.ExitCode() == helperUndone:
		_, err = report("undone", "Undone on the device")
		return err
	case errors.As(err, &exit) && exit.ExitCode() == helperRefused:
		_, _ = report("refused", "Refused or declined on the device; nothing was changed")
		return errors.New("nothing was changed")
	}
	_, _ = report("failed", "The change failed on the device")
	return errors.New("the change failed; see the message above")
}
