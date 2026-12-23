#!/usr/bin/env python3
"""End-to-end test: builds the control plane and agent for this OS, enrolls the
agent against a throwaway database and exercises the real protocol."""
import http.cookiejar
import json
import os
import pathlib
import platform
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

ROOT = pathlib.Path(__file__).resolve().parent.parent
EXE = ".exe" if platform.system() == "Windows" else ""
PASSWORD = "e2e-password-123456"


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


class API:
    def __init__(self, base):
        self.base = base
        jar = http.cookiejar.CookieJar()
        self.opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))

    def call(self, path, body=None, method=None):
        req = urllib.request.Request(
            self.base + "/api/v1" + path,
            data=None if body is None else json.dumps(body).encode(),
            method=method,
            headers={"Content-Type": "application/json", "Origin": self.base},
        )
        try:
            with self.opener.open(req, timeout=30) as res:
                raw = res.read()
                return res.status, json.loads(raw) if raw else {}
        except urllib.error.HTTPError as err:
            return err.code, json.loads(err.read() or b"{}")


def wait(what, check, timeout=40):
    end = time.time() + timeout
    last = None
    while time.time() < end:
        try:
            last = check()
            if last:
                return last
        except (OSError, urllib.error.URLError) as err:
            last = err
        time.sleep(0.5)
    raise AssertionError(f"timed out waiting for {what}: {last}")


def check(condition, message):
    if not condition:
        raise AssertionError(message)
    print("ok  ", message)


def build(work):
    for service, name in (("core", "core"), ("agent", "agent")):
        subprocess.run(
            ["go", "build", "-o", str(work / (name + EXE)), f"./cmd/{name}"],
            cwd=ROOT / "services" / service,
            check=True,
        )


def scenario(api, work, run_agent):
    status, body = api.call("/enrollment-tokens", {"label": "e2e"})
    check(status == 201, "enrollment token created")
    config = work / "agent.json"
    shared = work / "shared"
    shared.mkdir()
    subprocess.run(
        [str(work / ("agent" + EXE)), "enroll", "--server", api.base, "--token", body["token"],
         "--name", "E2E", "--config", str(config), "--file-roots", str(shared), "--allow-file-write"],
        check=True,
    )
    run_agent(config)

    def online():
        _, data = api.call("/devices")
        found = [d for d in data["devices"] if d["name"] == "E2E"]
        return found[0] if found and found[0]["status"] == "online" and found[0].get("metrics") else None

    device = wait("agent online", online)
    metrics = device["metrics"]
    check(device["agent_version"] == (ROOT / "VERSION").read_text().strip(), "agent reports the release version")
    check(metrics.get("memory_total_bytes", 0) > 0, "memory is measured")
    check(metrics.get("interfaces"), "network interfaces are reported")
    check(device.get("detected_lan_ip"), f"LAN address detected: {device.get('detected_lan_ip')}")
    status, diag = api.call(f"/devices/{device['id']}/wake-diagnostics")
    check(status == 200 and diag["checks"], "wake diagnostics answer")
    status, action = api.call(f"/devices/{device['id']}/actions", {"action_type": "ping_agent"})
    check(status in (200, 202), f"ping action ({status})")
    return device


def main():
    with tempfile.TemporaryDirectory(ignore_cleanup_errors=True) as tmp:
        work = pathlib.Path(tmp)
        build(work)
        port = free_port()
        base = f"http://127.0.0.1:{port}"
        env = dict(
            os.environ,
            COMPUTE_HUB_ENV="development",
            COMPUTE_HUB_LISTEN_ADDR=f"127.0.0.1:{port}",
            COMPUTE_HUB_DB_PATH=str(work / "db.sqlite"),
            COMPUTE_HUB_ADMIN_EMAIL="e2e@example.com",
            COMPUTE_HUB_ADMIN_PASSWORD=PASSWORD,
            COMPUTE_HUB_COOKIE_SECURE="false",
            COMPUTE_HUB_ALLOWED_ORIGINS=base,
            COMPUTE_HUB_HEARTBEAT_INTERVAL="5s",
        )
        procs, logs = [], []

        def start(name, args, environment=None):
            log = open(work / f"{name}.log", "w")
            logs.append((name, log))
            procs.append(subprocess.Popen(args, env=environment, stdout=log, stderr=log))
            return procs[-1]

        try:
            start("core", [str(work / ("core" + EXE))], env)
            api = API(base)
            wait("control plane", lambda: api.call("/auth/status")[0] == 200)
            check(api.call("/auth/login", {"email": "e2e@example.com", "password": PASSWORD})[0] == 200, "sign in")
            scenario(api, work, lambda cfg: start("agent", [str(work / ("agent" + EXE)), "run", "--config", str(cfg)]))
            print("\nend-to-end test passed")
        except BaseException:
            for name, log in logs:
                log.flush()
                print(f"\n----- {name} log -----")
                print((work / f"{name}.log").read_text(errors="replace")[-4000:])
            raise
        finally:
            for p in procs:
                p.terminate()
            for p in procs:
                try:
                    p.wait(10)
                except subprocess.TimeoutExpired:
                    p.kill()
            for _, log in logs:
                log.close()


if __name__ == "__main__":
    sys.exit(main())
