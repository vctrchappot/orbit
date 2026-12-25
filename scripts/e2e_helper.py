#!/usr/bin/env python3
"""End-to-end test of the privileged helper against the real SSH server and
firewall of this machine. It changes system settings and needs administrator
rights without a password, so it only runs on throwaway CI machines."""
import json
import os
import pathlib
import platform
import re
import shutil
import subprocess
import sys
import tempfile
import time

from e2e import API, EXE, PASSWORD, ROOT, check, free_port, wait

SYSTEM = platform.system()
GOOS = {"Linux": "linux", "Darwin": "darwin", "Windows": "windows"}[SYSTEM]
ARCH = "arm64" if platform.machine().lower() in ("arm64", "aarch64") else "amd64"
HELPER = {
    "Linux": "/usr/local/libexec/orbit-helper",
    "Darwin": "/Library/PrivilegedHelperTools/orbit-helper",
    "Windows": r"C:\Program Files\OrbitHelper\orbit-helper.exe",
}[SYSTEM]


def admin(*cmd, ok=True):
    """Runs a command as administrator and returns what it prints."""
    cmd = cmd if SYSTEM == "Windows" else ("sudo", "-n", *cmd)
    res = subprocess.run(cmd, capture_output=True, text=True)
    if ok and res.returncode:
        raise AssertionError(f"{cmd}: {res.stdout}{res.stderr}")
    return res.stdout + res.stderr


def answer(cmd, replies, timeout=180):
    """Runs a command in a terminal of its own and answers its questions."""
    import pty
    import select

    pid, fd = pty.fork()
    if pid == 0:
        os.execvp(cmd[0], cmd)
    out, replies, end = "", list(replies), time.time() + timeout
    asked = 0
    while time.time() < end:
        if not select.select([fd], [], [], 1)[0]:
            continue
        try:
            data = os.read(fd, 4096)
        except OSError:
            break
        if not data:
            break
        out += data.decode(errors="replace")
        if replies and out.count("[y/N]") > asked:
            asked += 1
            os.write(fd, (replies.pop(0) + "\n").encode())
    else:
        os.kill(pid, 9)
        raise AssertionError(f"{cmd}: no end after {timeout} s\n{out}")
    return os.waitstatus_to_exitcode(os.waitpid(pid, 0)[1]), out


class Device:
    def __init__(self, api, work, config):
        self.api, self.work, self.config = api, work, config
        self.id = None

    def security(self):
        # The device also looks on its own, for example right after a change.
        for _ in range(60):
            status, body = self.api.call(f"/devices/{self.id}/security/scan", {})
            if status != 409:
                break
            time.sleep(1)
        check(status == 200, f"device looked at itself ({status} {body if status != 200 else ''})")
        return body

    def plan(self, change):
        status, body = self.api.call(f"/devices/{self.id}/security/plan", {"change": change})
        check(status == 200, f"plan answered ({status} {body if status != 200 else body['mode']})")
        return body

    def settled(self, change_id, states):
        def look():
            found = [c for c in self.api.call("/security/changes")[1]["changes"] if c["id"] == change_id]
            busy = ("checking", "applying", "verifying", "waiting")
            return found[0] if found and (found[0]["status"] in states or found[0]["status"] not in busy) else None

        c = wait(f"change is {' or '.join(states)}", look, 120)
        check(c["status"] in states, f"status {c['status']}: {c.get('message')} {json.dumps(c['checks'])}")
        return c

    def start(self, **payload):
        status, body = self.api.call(f"/devices/{self.id}/security/changes", {"password": PASSWORD, "confirm": True, **payload})
        check(status in (200, 201, 202), f"change accepted ({status} {body if status >= 300 else ''})")
        return body["change"]["id"]

    def apply(self, decision, **payload):
        change_id = self.start(**payload)
        self.settled(change_id, ("confirm",))
        yield change_id
        status, body = self.api.call(f"/security/changes/{change_id}/{decision}", {})
        check(status == 200, f"{decision} accepted ({status} {body if status != 200 else ''})")
        self.settled(change_id, ("kept",) if decision == "keep" else ("undone",))


def sshd(setting):
    found = re.search(rf"^{setting} (.*)$", admin("sshd" if shutil.which("sshd") else "/usr/sbin/sshd", "-T"), re.M | re.I)
    return found.group(1) if found else None


def prepare_linux():
    env = "DEBIAN_FRONTEND=noninteractive"
    admin("env", env, "apt-get", "update", "-qq")
    admin("env", env, "apt-get", "install", "-y", "-qq", "openssh-server", "ufw")
    admin("systemctl", "enable", "--now", "ssh")
    admin("ufw", "--force", "disable")
    # As on a freshly installed server, where the image's own drop-ins are gone.
    admin("sh", "-c", "rm -f /etc/ssh/sshd_config.d/*.conf && systemctl restart ssh")
    # Signing in needs a home directory that only its owner can write to.
    subprocess.run(["chmod", "go-w", str(pathlib.Path.home())], check=True)


def linux_ssh(dev):
    off = {"ssh": {"password_auth": False, "root_login": "no", "max_auth_tries": 4}}
    check(sshd("passwordauthentication") == "yes", "password login is on at first")
    status, body = dev.api.call(f"/devices/{dev.id}/security/plan", {"change": {"ssh": {"password_auth": False, "pubkey_auth": False}}})
    check(status == 400 and body["error"]["code"] == "invalid_change", "turning off every way to sign in is refused at once")

    # Without a key of a person the helper must refuse to turn passwords off.
    if "ssh-" in admin("sh", "-c", "cat /home/*/.ssh/authorized_keys /root/.ssh/authorized_keys 2>/dev/null; true"):
        print("  - this image already has a key, so nobody would be locked out")
    else:
        refused = dev.plan({"ssh": {"password_auth": False}})
        check((refused["refusal"] or {}).get("code") == "lockout", "password login stays on while nobody has a key")
    key = dev.work / "id"
    subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", str(key)], check=True)
    status, body = dev.api.call("/security/keys", {"label": "e2e", "public_key": key.with_suffix(".pub").read_text().strip(),
                                                   "device_ids": [dev.id], "from": [], "password": PASSWORD})
    check(status == 201, f"key added ({status} {body if status != 201 else ''})")
    wait("key is on the device", lambda: any(d["state"] == "active" for k in dev.api.call("/security/keys")[1]["keys"] for d in k["devices"]), 60)
    login = ["ssh", "-i", str(key), "-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=no",
             "-o", "UserKnownHostsFile=/dev/null", "127.0.0.1", "echo signed-in"]
    check("signed-in" in subprocess.run(login, capture_output=True, text=True).stdout, "the key opens a real SSH session")

    plan = dev.plan(off)
    check(plan["checked_on_device"] and not plan["refusal"] and len(plan["steps"]) == 3, f"dry run on the device ({plan})")
    check(sshd("passwordauthentication") == "yes", "the dry run changed nothing")
    for _ in dev.apply("undo", change=off):
        check(sshd("passwordauthentication") == "no", "password login is off for now")
    check(sshd("passwordauthentication") == "yes", "undo brought password login back")
    check("signed-in" in subprocess.run(login, capture_output=True, text=True).stdout, "SSH answers after the undo")
    for _ in dev.apply("keep", change=off):
        pass
    check((sshd("passwordauthentication"), sshd("permitrootlogin"), sshd("maxauthtries")) == ("no", "no", "4"), "the change stays")
    check("signed-in" in subprocess.run(login, capture_output=True, text=True).stdout, "the key still works")

    weaker = dev.plan({"ssh": {"password_auth": True}})
    check((weaker["refusal"] or {}).get("code") == "weakens", "the device refuses to weaken itself")


def linux_firewall(dev):
    ssh_rule = {"id": "ssh", "action": "allow", "protocol": "tcp", "port": 22, "source": "10.0.0.0/8", "label": "SSH"}
    # The strict policy does not let a port be opened to everybody.
    public = dev.plan({"firewall": {"rules": [{**ssh_rule, "source": ""}]}})
    check((public["refusal"] or {}).get("code") == "weakens", "a rule for everybody is refused")
    closed = dev.plan({"firewall": {"enabled": True, "default_inbound": "deny", "rules": []}})
    check((closed["refusal"] or {}).get("code") == "lockout", "a firewall that blocks SSH is refused")
    for _ in dev.apply("keep", change={"firewall": {"enabled": True, "default_inbound": "deny", "rules": [ssh_rule]}}):
        check("Status: active" in admin("ufw", "status"), "ufw is on")
    status = admin("ufw", "status", "verbose")
    check("22/tcp" in status and "deny (incoming)" in status, "ufw lets only the rule in")
    report = dev.security()["report"]
    check(report["firewall"]["enabled"] and any(r["port"] == 22 for r in report["firewall"]["rules"]), "Orbit reads the rules back")
    extra = {**ssh_rule, "id": "web", "port": 8443, "label": "Web"}
    for _ in dev.apply("undo", change={"firewall": {"rules": [ssh_rule, extra]}}):
        check("8443/tcp" in admin("ufw", "status"), "second rule is there for now")
    check("8443/tcp" not in admin("ufw", "status"), "undo removed the second rule")

    backups = report["helper"]["status"]["backups"]
    check(len(backups) >= 2, f"backups were made ({len(backups)})")


def mac_firewall(dev):
    tool = "/usr/libexec/ApplicationFirewall/socketfilterfw"
    was = dev.security()["report"]["firewall"]
    change = {"firewall": {"enabled": True, "stealth": True}}
    if was["enabled"] and was["stealth"]:
        check("steps" in dev.plan(change) and not dev.plan(change)["steps"], "nothing to change on this image")
        return
    for _ in dev.apply("undo", change=change):
        check("enabled" in admin(tool, "--getglobalstate"), "the firewall is on for now")
    now = dev.security()["report"]["firewall"]
    check((now["enabled"], now["stealth"]) == (was["enabled"], was["stealth"]), "undo brought the old state back")
    for _ in dev.apply("keep", change=change):
        pass
    now = dev.security()["report"]["firewall"]
    check(now["enabled"] and now["stealth"], "the change stays")


def windows_firewall(dev):
    def rule_there():
        return "18443" in admin("powershell", "-NoProfile", "-Command",
                                "Get-NetFirewallRule -Group Orbit -ErrorAction SilentlyContinue | Get-NetFirewallPortFilter | Out-String; exit 0")

    change = {"firewall": {"rules": [{"id": "web", "action": "allow", "protocol": "tcp", "port": 18443, "source": "100.64.0.0/10", "label": "Web"}]}}
    plan = dev.plan(change)
    if (plan["refusal"] or {}).get("code") == "weakens":
        admin(HELPER, "policy", "--allow-weaken=true")
        dev.security()
    for _ in dev.apply("undo", change=change):
        check(rule_there(), "the rule is there for now")
    check(not rule_there(), "undo removed the rule")
    for _ in dev.apply("keep", change=change):
        pass
    check(rule_there(), "the rule stays")


def by_hand(dev):
    """The way without an installed helper: a person applies it on the device."""
    agent = str(dev.work / "agent")
    tries = {"ssh": {"max_auth_tries": 3}} if SYSTEM == "Linux" else {"firewall": {"stealth": True}}
    if not dev.plan(tries)["steps"]:
        print("  - applying by hand: nothing to change on this image")
        return
    # Several rounds: an answer must never get lost between sudo and the helper.
    for reply, state in (*[(["y", "n"], "undone")] * 6, (["y", "y"], "kept")):
        change_id = dev.start(change=tries, mode="manual")
        _, out = answer([agent, "security", "apply", change_id, "--config", str(dev.config)], reply, timeout=60)
        got = dev.settled(change_id, (state,))
        check(got["mode"] == "manual", f"applied by hand and {state}\n" if "[y/N]" in out else out)
    if SYSTEM == "Linux":
        check(sshd("maxauthtries") == "3", "the change by hand stays")
    check(not os.path.exists(HELPER), "applying by hand installed nothing")


def scenario(api, work, start_agent, update_key):
    status, body = api.call("/enrollment-tokens", {"label": "helper"})
    check(status == 201, "enrollment token created")
    config = work / "agent.json"
    subprocess.run([str(work / ("agent" + EXE)), "enroll", "--server", api.base, "--token", body["token"], "--name", "Helper",
                    "--config", str(config), "--allow-terminal", "--allow-ssh-keys", "--update-key", update_key], check=True)
    start_agent(config)
    dev = Device(api, work, config)

    def online():
        found = [d for d in api.call("/devices")[1]["devices"] if d["name"] == "Helper" and d["status"] == "online" and d.get("metrics")]
        return found[0] if found else None

    dev.id = wait("agent online", online)["id"]
    state = dev.security()
    check(not state["report"]["helper"]["installed"], "no helper at first")

    if SYSTEM != "Windows":
        by_hand(dev)
        code, out = answer([str(work / "agent"), "helper", "setup", "--config", str(config)], ["y"])
        check(code == 0 and state["key_id"] in out, f"helper installed, showing the key of this server\n{out}")
    else:
        key = json.loads(subprocess.run([sys.executable, "-c", AGENT_KEY, api.base, str(config)], capture_output=True, text=True, check=True).stdout)["server_key"]
        admin(str(work / "releases" / "helper" / f"{GOOS}-{ARCH}" / ("orbit-helper" + EXE)), "install", "--yes",
              "--user", os.environ["USERNAME"], "--device", dev.id, "--server-key", key)

    def helper_on():
        rep = dev.security()["report"]["helper"]
        return rep.get("status") if rep["installed"] else None

    status = wait("helper answers", helper_on, 60)
    check(status["enabled"] and status["key_id"] == state["key_id"] and not status["allow_weaken"], "helper runs with the strict policy")
    # The files that decide about the rights are out of the user's reach.
    if SYSTEM != "Windows":
        check(not os.access(HELPER, os.W_OK), "the helper program cannot be replaced by the user")

    if SYSTEM == "Linux":
        linux_ssh(dev)
        linux_firewall(dev)
    elif SYSTEM == "Darwin":
        mac_firewall(dev)
    else:
        windows_firewall(dev)

    check(api.call(f"/devices/{dev.id}/security/helper/off", {"confirm": True})[0] in (200, 204), "helper turned off in the dashboard")
    wait("helper is off", lambda: dev.security()["report"]["helper"]["status"]["enabled"] is False, 30)
    admin(HELPER, "enable")
    wait("only the device turns it on again", lambda: helper_on() and helper_on()["enabled"], 60)
    if SYSTEM == "Windows":
        admin(HELPER, "uninstall", "--purge")
        check(not os.path.exists(HELPER), "helper removed")
    else:
        code, out = answer([str(work / "agent"), "helper", "remove", "--purge", "--config", str(config)], [])
        check(code == 0 and not os.path.exists(HELPER), f"helper removed\n{out}")
    wait("Orbit sees that it is gone", lambda: not dev.security()["report"]["helper"]["installed"], 60)
    trail = {e["action"] for e in api.call("/audit-logs?limit=200")[1]["audit_logs"]}
    check(any(a.startswith("security.") for a in trail), f"the changes are in the activity log ({sorted(trail)})")


AGENT_KEY = """
import json, sys, urllib.request
token = json.load(open(sys.argv[2]))["agent_token"]
req = urllib.request.Request(sys.argv[1] + "/api/v1/agent/security", headers={"Authorization": "Bearer " + token})
print(urllib.request.urlopen(req).read().decode())
"""


def main():
    if os.environ.get("ORBIT_HELPER_E2E") != "throwaway":
        sys.exit("This test changes the SSH server and the firewall of this machine.\n"
                 "It is meant for CI machines that are thrown away: ORBIT_HELPER_E2E=throwaway")
    if SYSTEM == "Linux":
        prepare_linux()
    with tempfile.TemporaryDirectory(ignore_cleanup_errors=True) as tmp:
        work = pathlib.Path(tmp)
        agent_src = ROOT / "services" / "agent"
        subprocess.run(["go", "build", "-o", str(work / ("core" + EXE)), "./cmd/core"], cwd=ROOT / "services" / "core", check=True)
        subprocess.run(["go", "build", "-o", str(work / ("agent" + EXE)), "./cmd/agent"], cwd=agent_src, check=True)
        subprocess.run(["go", "build", "-o", str(work / ("release" + EXE)), "./cmd/release"], cwd=agent_src, check=True)
        bins = work / "bins" / f"{GOOS}-{ARCH}"
        bins.mkdir(parents=True)
        shutil.copy(work / ("agent" + EXE), bins / ("compute-hub-agent" + EXE))
        subprocess.run(["go", "build", "-o", str(bins / ("orbit-helper" + EXE)), "./cmd/helper"], cwd=agent_src, check=True)
        release = str(work / ("release" + EXE))
        subprocess.run([release, "keygen", "--key", str(work / "release.key")], check=True)
        subprocess.run([release, "sign", "--key", str(work / "release.key"), "--bin", str(work / "bins"), "--out", str(work / "releases")], check=True)

        base = f"http://127.0.0.1:{(port := free_port())}"
        env = dict(os.environ, COMPUTE_HUB_ENV="development", COMPUTE_HUB_LISTEN_ADDR=f"127.0.0.1:{port}",
                   COMPUTE_HUB_DB_PATH=str(work / "db.sqlite"), COMPUTE_HUB_RELEASE_DIR=str(work / "releases"),
                   COMPUTE_HUB_ADMIN_EMAIL="e2e@example.com", COMPUTE_HUB_ADMIN_PASSWORD=PASSWORD, COMPUTE_HUB_COOKIE_SECURE="false",
                   COMPUTE_HUB_ALLOWED_ORIGINS=base, COMPUTE_HUB_HEARTBEAT_INTERVAL="5s")
        procs = []

        def start(name, args, environment=None):
            with open(work / f"{name}.log", "w") as log:
                procs.append((name, subprocess.Popen(args, env=environment, stdout=log, stderr=log)))

        try:
            start("core", [str(work / ("core" + EXE))], env)
            api = API(base)
            wait("control plane", lambda: api.call("/auth/status")[0] == 200)
            check(api.call("/auth/login", {"email": "e2e@example.com", "password": PASSWORD})[0] == 200, "sign in")
            scenario(api, work, lambda cfg: start("agent", [str(work / ("agent" + EXE)), "run", "--config", str(cfg)]),
                     (work / "release.key.pub").read_text().strip())
            print("\nhelper end-to-end test passed")
        except BaseException:
            for name, _ in procs:
                print(f"\n----- {name} log -----\n" + (work / f"{name}.log").read_text(errors="replace")[-4000:])
            if SYSTEM == "Linux":
                print("\n----- helper log -----\n" + admin("journalctl", "-u", "orbit-helper", "--no-pager", "-n", "60", ok=False))
            raise
        finally:
            for _, p in procs:
                p.terminate()
            for _, p in procs:
                try:
                    p.wait(10)
                except subprocess.TimeoutExpired:
                    p.kill()


if __name__ == "__main__":
    main()
