#!/usr/bin/env python3
"""End-to-end test: builds the control plane and agent for this OS, enrolls the
agent against a throwaway database and exercises the real protocol."""
import base64
import hashlib
import http.cookiejar
import http.server
import json
import os
import pathlib
import platform
import socket
import subprocess
import sys
import tempfile
import threading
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
        self.jar = jar
        self.opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))

    def raw(self, path, data=None, method=None):
        req = urllib.request.Request(
            self.base + "/api/v1" + path, data=data, method=method,
            headers={"Origin": self.base, "Content-Type": "application/octet-stream"},
        )
        try:
            with self.opener.open(req, timeout=60) as res:
                return res.status, res.read()
        except urllib.error.HTTPError as err:
            return err.code, err.read()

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


class WebSocket:
    """Just enough of RFC 6455 for the tests, without third-party packages."""

    def __init__(self, api, path):
        host, port = api.base.removeprefix("http://").split(":")
        self.sock = socket.create_connection((host, int(port)), timeout=30)
        cookie = "; ".join(f"{c.name}={c.value}" for c in api.jar)
        self.sock.sendall((
            f"GET /api/v1{path} HTTP/1.1\r\nHost: {host}:{port}\r\nOrigin: {api.base}\r\n"
            f"Cookie: {cookie}\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"
            f"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: {base64.b64encode(os.urandom(16)).decode()}\r\n\r\n"
        ).encode())
        self.file = self.sock.makefile("rb")
        status = self.file.readline().decode()
        while self.file.readline() not in (b"\r\n", b""):
            pass
        if "101" not in status:
            raise AssertionError(f"websocket {path}: {status.strip()}")

    def send(self, data, opcode=2):
        mask = os.urandom(4)
        head = bytes([0x80 | opcode])
        if len(data) < 126:
            head += bytes([0x80 | len(data)])
        else:
            head += bytes([0x80 | 126]) + len(data).to_bytes(2, "big")
        self.sock.sendall(head + mask + bytes(b ^ mask[i % 4] for i, b in enumerate(data)))

    def recv(self):
        """Returns (opcode, payload) of the next data or close frame."""
        while True:
            first, second = self.file.read(2)
            opcode, size = first & 0x0F, second & 0x7F
            if size == 126:
                size = int.from_bytes(self.file.read(2), "big")
            elif size == 127:
                size = int.from_bytes(self.file.read(8), "big")
            payload = self.file.read(size)
            if opcode == 9:
                self.send(payload, 10)
                continue
            if opcode != 10:
                return opcode, payload

    def read_until(self, marker, timeout=30):
        seen, end = b"", time.time() + timeout
        while marker not in seen and time.time() < end:
            opcode, payload = self.recv()
            if opcode == 8:
                raise AssertionError(f"closed: {payload[2:]!r} after {seen[-300:]!r}")
            seen += payload
        return marker in seen

    def close(self):
        self.sock.close()


def echo_server():
    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            self.send_response(200)
            self.end_headers()
            self.wfile.write(b"hello from the device")

        def log_message(self, *args):
            pass

    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    return server


def remote_access(api, device, shared):
    base = f"/devices/{device['id']}"
    status, _ = api.call(base + "/remote-access", {"password": "wrong", "kind": "terminal"})
    check(status == 403, "terminal needs the right password")
    status, body = api.call(base + "/remote-access", {"password": PASSWORD, "kind": "terminal"})
    check(status == 200, "terminal ticket issued")
    term = WebSocket(api, f"{base}/terminal/ws?ticket={body['ticket']}&cols=100&rows=30")
    time.sleep(3)
    command = 'echo "orbit-$(40+2)"\r' if platform.system() == "Windows" else "echo orbit-$((40+2))\r"
    term.send(command.encode())
    term.send(json.dumps({"type": "resize", "cols": 120, "rows": 40}).encode(), 1)
    check(term.read_until(b"orbit-42"), "shell runs a command through the browser terminal")
    term.send(b"exit 3\r")
    check(term.read_until(b'"type":"exit","code":3'), "leaving the shell is reported to the browser")
    try:
        while term.recv()[0] != 8:
            pass  # Windows still sends its last output
        ended = True
    except TimeoutError:
        ended = False
    except (ValueError, OSError):
        ended = True  # dropped without a close frame
    check(ended, "and ends the connection")
    term.close()
    try:
        WebSocket(api, f"{base}/terminal/ws?ticket={body['ticket']}").close()
        reused = True
    except AssertionError:
        reused = False
    check(not reused, "terminal ticket works once")

    server = echo_server()
    port = server.server_address[1]
    status, body = api.call(base + "/tunnels", {"port": port, "ttl_minutes": 5})
    check(status == 201, f"tunnel opened ({status} {body})")
    with urllib.request.urlopen(f"http://{body['tunnel']['address']}/", timeout=20) as res:
        check(res.read() == b"hello from the device", "HTTP request travels through the tunnel")
    check(api.call("/tunnels/" + body["tunnel"]["id"], method="DELETE")[0] == 204, "tunnel closed")

    fwd = WebSocket(api, f"{base}/forward/ws?port={port}")
    fwd.send(b"GET / HTTP/1.0\r\n\r\n")
    check(fwd.read_until(b"hello from the device"), "port forward over websocket")
    fwd.close()
    server.shutdown()

    _, listing = api.call(base)
    root = listing["device"]["capabilities"]["file_roots"][0]["id"]
    data = os.urandom(12 << 20)  # larger than the 5 MiB message limit
    query = f"root={root}&path=big.bin"
    status, raw = api.raw(f"{base}/files/stream?{query}", data, "PUT")
    check(status == 200, f"12 MiB upload ({status} {raw[:200]!r})")
    check((shared / "big.bin").read_bytes() == data, "uploaded file is identical")
    status, got = api.raw(f"{base}/files/download?{query}")
    check(status == 200 and hashlib.sha256(got).digest() == hashlib.sha256(data).digest(), "download is identical")
    check(api.raw(f"{base}/files/stream?{query}", b"x", "PUT")[0] != 200, "no silent overwrite")
    check(api.raw(f"{base}/files/download?root={root}&path=../agent.json")[0] != 200, "cannot leave the shared folder")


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
    for service, name in (("core", "core"), ("agent", "agent"), ("agent", "orbit")):
        subprocess.run(
            ["go", "build", "-o", str(work / (name + EXE)), f"./cmd/{name}"],
            cwd=ROOT / "services" / service,
            check=True,
        )


DEMO_APP = """
import http.server, os, sys
class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200); self.end_headers()
        if self.path == "/quit":
            os._exit(0)
        self.wfile.write(str(os.getpid()).encode())
    def log_message(self, *args):
        pass
http.server.ThreadingHTTPServer(("127.0.0.1", int(sys.argv[1])), Handler).serve_forever()
"""


def register_demo_app(work, config):
    """A small web server the agent may start, stop and keep running."""
    script = work / "demo_app.py"
    port = free_port()
    script.write_text(f"#!{sys.executable}\n" + DEMO_APP)
    script.chmod(0o755)
    program = ["--path", sys.executable, "--arg", str(script)] if os.name == "nt" else ["--path", str(script)]
    subprocess.run([str(work / ("agent" + EXE)), "app", "add", "--config", str(config), "--name", "Demo App",
                    *program, "--arg", str(port), "--port", str(port)], check=True)
    return port


def listening(port):
    with socket.socket() as s:
        s.settimeout(1)
        return s.connect_ex(("127.0.0.1", port)) == 0


def app_pid(port):
    with urllib.request.urlopen(f"http://127.0.0.1:{port}/", timeout=5) as answer:
        return answer.read()


def quit_app(port):
    """Makes the demo app die by itself, like a crash."""
    try:
        urllib.request.urlopen(f"http://127.0.0.1:{port}/quit", timeout=5).read()
    except ConnectionError:
        pass  # Windows reports the sudden end as a reset


def fleet_care(api, device, port):
    base = f"/devices/{device['id']}"

    def state():
        _, data = api.call("/devices")
        for d in data["devices"]:
            for service in d.get("services") or []:
                if d["id"] == device["id"] and service["id"] == "app":
                    return service["apps"][0]["state"]

    wait("registered app reported", lambda: state() == "stopped")
    params = {"service": "app", "target": "demo-app"}
    status, body = api.call(base + "/actions", {"action_type": "service_start", "params": params})
    check(status in (200, 202), f"start app accepted ({status} {body})")
    wait("app is listening", lambda: listening(port), 60)
    wait("app reported running", lambda: state() == "running", 60)
    check(True, "registered app started through Orbit")
    check(api.call(base + "/watches", {**params, "enabled": True}, method="PUT")[0] == 204, "app is kept running")
    _, procs = api.call(base + "/processes")
    check(procs.get("processes"), "process list from the device")
    # Orbit can be back faster than this script looks, so a new process is the proof.
    before = app_pid(port)
    quit_app(port)
    wait("app restarted on its own", lambda: app_pid(port) not in (b"", before), 90)
    check(True, "stopped app was restored automatically")
    wait("app reported running again", lambda: state() == "running", 60)
    status, body = api.call(base + "/actions", {"action_type": "service_stop", "params": params, "confirm": True})
    check(status in (200, 202), f"stop app accepted ({status} {body})")
    wait("app stopped", lambda: not listening(port), 60)
    wait("watch removed", lambda: api.call(base + "/watches")[1]["watches"] == [], 10)
    check(True, "stopping by hand ends keep-running")
    _, logs = api.call(base + "/agent-logs")
    check(any("connected to control plane" in line for line in logs.get("lines", [])), "agent log readable")
    status, labelled = api.call(base + "/labels", {"group": "Lab", "tags": ["GPU", "gpu", " x "]}, method="PUT")
    check(status == 200 and labelled["device"]["group"] == "Lab" and labelled["device"]["tags"] == ["gpu", "x"], "group and tags saved")
    status, diag = api.call("/diagnostics")
    check(status == 200 and isinstance(diag["issues"], list), "diagnostics answer")


def session(api, device, port):
    """An on-demand session plus an automation that reacts to the program stopping."""
    dev, app = device["id"], {"service": "app", "target": "demo-app"}
    status, body = api.call("/workflows", {"name": "Dev session", "steps": [
        {"type": "wake_device", "device_id": dev},
        {"type": "wait_for_online", "device_id": dev},
        {"type": "service_action", "device_id": dev, "action_type": "service_start", **app},
        {"type": "wait_for_service", "device_id": dev, **app},
    ]})
    check(status == 201, f"session saved ({status} {body})")
    session_id = body["workflow"]["id"]
    status, body = api.call("/workflows", {"name": "On stop", "trigger": {"type": "service_stopped", "device_id": dev, **app},
                                           "steps": [{"type": "notify", "message": "stopped"}]})
    check(status == 201, f"automation saved ({status} {body})")
    automation_id = body["workflow"]["id"]

    def job(workflow_id):
        jobs = api.call(f"/jobs?workflow_id={workflow_id}")[1]["jobs"]
        return jobs[0] if jobs and jobs[0]["status"] in ("succeeded", "failed") else None

    check(api.call(f"/workflows/{session_id}/run", {})[0] == 202, "session started")
    done = wait("session finished", lambda: job(session_id), 180)
    check(done["status"] == "succeeded" and listening(port), f"session started the app and saw it run ({done.get('error_message')})")
    time.sleep(7)  # one heartbeat with the app running
    quit_app(port)
    done = wait("automation ran", lambda: job(automation_id), 90)
    check(done["status"] == "succeeded", "stopping the program started the automation")


def cli(api, work, device):
    """The orbit command line: sign in, list, run a workflow, forward a port."""
    binary = str(work / ("orbit" + EXE))
    env = dict(os.environ, ORBIT_CONFIG=str(work / "cli.json"))
    for name in ("ORBIT_URL", "ORBIT_TOKEN"):
        env.pop(name, None)

    def orbit(*args, stdin=""):
        return subprocess.run([binary, *args], input=stdin, env=env, capture_output=True, text=True,
                              encoding="utf-8", timeout=120)

    out = orbit("login", "--server", api.base, "--email", "e2e@example.com", stdin=PASSWORD + "\n")
    check(out.returncode == 0, f"cli sign in ({out.stderr.strip()})")
    check("E2E" in orbit("devices").stdout, "cli lists devices")
    out = orbit("run", "Dev session")
    check(out.returncode == 0, f"cli runs a session ({out.stdout}{out.stderr})")
    server = echo_server()
    local = free_port()
    forward = subprocess.Popen([binary, "forward", device["name"], str(server.server_address[1]), "--local", str(local)],
                               env=env, stdout=subprocess.DEVNULL, stderr=subprocess.STDOUT)
    try:
        wait("cli forward listening", lambda: listening(local), 20)
        with urllib.request.urlopen(f"http://127.0.0.1:{local}/", timeout=20) as res:
            check(res.read() == b"hello from the device", "cli forwards a device port")
    finally:
        forward.terminate()
        forward.wait(10)
        server.shutdown()
    check(orbit("logout").returncode == 0 and orbit("devices").returncode != 0, "cli sign out ends the session")


def database_backup(api, work):
    """Download from the dashboard, then the server's own backup and restore."""
    check(api.raw("/system/backup", b'{"password":"wrong"}', "POST")[0] == 403, "backup needs the password")
    status, data = api.raw("/system/backup", json.dumps({"password": PASSWORD}).encode(), "POST")
    check(status == 200 and data.startswith(b"SQLite format 3"), "database downloaded")
    copy = work / "download.db"
    copy.write_bytes(data)
    core = str(work / ("core" + EXE))
    env = dict(os.environ, COMPUTE_HUB_DB_PATH=str(work / "restored.sqlite"), COMPUTE_HUB_LISTEN_ADDR=f"127.0.0.1:{free_port()}")
    out = subprocess.run([core, "restore", str(copy)], env=env, capture_output=True, text=True)
    check(out.returncode == 0, f"download restores ({out.stderr.strip()})")
    out = subprocess.run([core, "backup"], env=env, capture_output=True, text=True)
    check(out.returncode == 0 and pathlib.Path(out.stdout.strip()).is_file(), "daily backup from the server binary")
    env["COMPUTE_HUB_LISTEN_ADDR"] = api.base.split("//")[1]
    out = subprocess.run([core, "restore", str(copy)], env=env, capture_output=True, text=True)
    check(out.returncode != 0, "no restore while the server runs")


# Stands in for docker so the real agent can be driven without one. It proves
# the protocol between server and agent, not the isolation of a container.
CONTAINER_SHIM = """#!/bin/sh
case "$1" in
  info) case "$0" in
    *podman) echo '{"host":{"cpus":8,"memTotal":17179869184,"cgroupControllers":["cpu","memory"],"security":{"rootless":false}}}' ;;
    *) echo '{"NCPU":8,"MemTotal":17179869184,"OSType":"linux","MemoryLimit":true,"CpuCfsQuota":true}' ;;
  esac ;;
  run) echo "job output from the runner"; [ "$ORBIT_JITCONFIG" = ZTJl ] && echo "configured"; sleep 2 ;;
esac
"""


class FakeGitHub:
    """One queued job in a private repository."""

    def __init__(self):
        self.runners, self.done = [], False
        fake = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def reply(self, status, body):
                data = json.dumps(body).encode()
                self.send_response(status)
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def job(self):
                state = "completed" if fake.done else "in_progress" if fake.runners else "queued"
                return {"id": 7, "run_id": 1, "name": "build", "workflow_name": "CI", "head_branch": "main",
                        "labels": ["self-hosted", "orbit", "orbit-s"], "status": state,
                        "conclusion": "success" if fake.done else None,
                        "runner_name": fake.runners[0] if fake.runners else None}

            def do_GET(self):
                path, _, query = self.path.partition("?")
                if path == "/repos/me/app":
                    return self.reply(200, {"private": True})
                if path == "/repos/me/app/actions/runs":
                    runs = [{"id": 1}] if not fake.done and "status=queued" in query else []
                    return self.reply(200, {"workflow_runs": runs})
                if path == "/repos/me/app/actions/runs/1/jobs":
                    return self.reply(200, {"jobs": [self.job()]})
                if path == "/repos/me/app/actions/jobs/7":
                    return self.reply(200, self.job())
                self.reply(404, {})

            def do_POST(self):
                body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
                fake.runners.append(body["name"])
                self.reply(201, {"runner": {"id": 9}, "encoded_jit_config": "ZTJl"})

            def do_DELETE(self):
                self.reply(204, {})

            def log_message(self, *args):
                pass

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.url = f"http://127.0.0.1:{self.server.server_address[1]}"


def ci_job(api, device, github):
    """A queued GitHub job runs on the agent and its output reaches the server."""
    status, body = api.call("/ci/settings", {"repos": ["me/app"], "token": "gh-token", "enabled": True,
                                             "suspend_minutes": 0, "password": PASSWORD}, method="PUT")
    check(status == 204, f"repository connected ({status} {body})")
    # The agent runs next to the server here; treat it as a separate node.
    check(api.call(f"/ci/nodes/{device['id']}", {"enabled": True, "primary": False}, method="PUT")[0] == 204, "node set up")

    def runner():
        found = api.call("/ci")[1]["runners"]
        return found[0] if found and found[0]["status"] in ("done", "failed") else None

    done = wait("CI job ran on the agent", runner, 90)
    check(done["status"] == "done", f"runner finished ({done.get('message')})")
    lines = api.call(f"/ci/runners/{done['name']}/log")[1]["lines"]
    check("job output from the runner" in lines and "configured" in lines, f"live output stored ({lines})")
    github.done = True
    wait("job completed", lambda: api.call("/ci")[1]["jobs"][0]["status"] == "completed", 60)
    check(len(github.runners) == 1, "exactly one runner for one job")


def scenario(api, work, run_agent, github=None):
    status, body = api.call("/enrollment-tokens", {"label": "e2e"})
    check(status == 201, "enrollment token created")
    config = work / "agent.json"
    shared = work / "shared"
    shared.mkdir()
    ci = ["--allow-ci", "--ci-image", "local/runner:test"] if github else []
    subprocess.run(
        [str(work / ("agent" + EXE)), "enroll", "--server", api.base, "--token", body["token"],
         "--name", "E2E", "--config", str(config), "--file-roots", str(shared), "--allow-file-write",
         "--allow-terminal", "--allow-tunnels", "--allow-service-control", *ci],
        check=True,
    )
    port = register_demo_app(work, config)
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
    remote_access(api, device, shared)
    fleet_care(api, device, port)
    session(api, device, port)
    cli(api, work, device)
    if github:
        ci_job(api, device, github)
    database_backup(api, work)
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
            COMPUTE_HUB_TUNNEL_HOST="127.0.0.1",
        )
        procs, logs = [], []
        github, agent_env = None, dict(os.environ)
        if os.name != "nt":
            github = FakeGitHub()
            env["COMPUTE_HUB_GITHUB_API"] = github.url
            (work / "bin").mkdir()
            # Inside a CI container (no new privileges) the agent rightly refuses
            # rootless podman, so only docker is imitated there.
            status = pathlib.Path("/proc/self/status")
            confined = status.exists() and "NoNewPrivs:\t1" in status.read_text()
            for name in ("docker",) if confined else ("docker", "podman"):
                (work / "bin" / name).write_text(CONTAINER_SHIM)
                (work / "bin" / name).chmod(0o755)
            agent_env["PATH"] = f"{work / 'bin'}{os.pathsep}{agent_env['PATH']}"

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
            scenario(api, work, lambda cfg: start("agent", [str(work / ("agent" + EXE)), "run", "--config", str(cfg)], agent_env),
                     github)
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
