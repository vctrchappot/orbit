#!/usr/bin/env python3
"""Fleet update against real processes (macOS or Linux, needs Go and Node).

systemctl is replaced by a small script that starts and stops the same programs,
so the real updater, signature checks, database backup, rollback and agent
self-update all run. Nothing outside a temporary directory is touched.
"""

import http.cookiejar
import http.server
import json
import os
import platform
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
GOOS = {"Darwin": "darwin", "Linux": "linux"}[platform.system()]
GOARCH = {"arm64": "arm64", "aarch64": "arm64", "x86_64": "amd64"}[platform.machine()]
CONFIG_PKG = "github.com/vctr/compute-hub/services/core/internal/config.Version"
AGENT_PKG = "github.com/vctr/compute-hub/services/agent/internal/client.AgentVersion"
PASSWORD = "e2e-password-123456"

FAKE_SYSTEMCTL = """#!/usr/bin/env python3
import json, os, signal, subprocess, sys, time
base = os.environ["FAKE_BASE"]
spec = json.load(open(os.path.join(base, "units.json")))
args = [a for a in sys.argv[1:] if not a.startswith("--")]
verb, units = args[0], [u.removesuffix(".service") for u in args[1:]]
for unit in units:
    pidfile = os.path.join(base, unit + ".pid")
    if verb == "stop" and os.path.exists(pidfile):
        pid = int(open(pidfile).read())
        try:
            os.kill(pid, signal.SIGTERM)
            for _ in range(100):
                os.kill(pid, 0)
                time.sleep(0.1)
            os.kill(pid, signal.SIGKILL)
        except ProcessLookupError:
            pass
        os.remove(pidfile)
    if verb == "start" and not os.path.exists(pidfile):
        log = open(os.path.join(base, unit + ".log"), "ab")
        env = dict(os.environ, **spec[unit]["env"])
        p = subprocess.Popen(spec[unit]["cmd"], env=env, stdout=log, stderr=log, start_new_session=True)
        if unit != "orbit-update":
            open(pidfile, "w").write(str(p.pid))
"""


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def run(*cmd, cwd=ROOT, env=None):
    return subprocess.run(cmd, cwd=cwd, env=env, check=True, capture_output=True, text=True).stdout


def check(label, ok, detail=""):
    print(("  ok    " if ok else "  FAIL  ") + label + ("" if ok else f": {detail}"))
    if not ok:
        raise SystemExit(1)


def wait(label, fn, timeout=90):
    end, last = time.time() + timeout, None
    while time.time() < end:
        try:
            last = fn()
            if last:
                print("  ok    " + label)
                return last
        except (OSError, ValueError, KeyError) as e:
            last = e
        time.sleep(1)
    check(label, False, last)


class Client:
    def __init__(self, url):
        self.url = url
        self.open = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar())).open

    def call(self, method, path, body=None, data=None, content_type="application/json"):
        if body is not None:
            data = json.dumps(body).encode()
        req = urllib.request.Request(self.url + path, data=data, method=method, headers={"Origin": self.url, "Content-Type": content_type})
        try:
            with self.open(req, timeout=60) as r:
                raw = r.read()
                return r.status, json.loads(raw) if raw else {}
        except urllib.error.HTTPError as e:
            return e.code, json.loads(e.read() or b"{}")


def build_release(work, key, version, broken=False):
    """An unsigned bundle laid out like `make dist-server-unsigned`, then sealed."""
    stage = os.path.join(work, "stage-" + version, "orbit-server")
    agents = os.path.join(stage, "releases", f"{GOOS}-{GOARCH}")
    web = os.path.join(stage, "web", "apps", "web")
    os.makedirs(agents)
    os.makedirs(web)
    run("go", "build", "-ldflags", f"-X {AGENT_PKG}={version}", "-o", os.path.join(agents, "compute-hub-agent"), "./cmd/agent", cwd=os.path.join(ROOT, "services", "agent"))
    core = os.path.join(stage, "compute-hub-core")
    if broken:
        with open(core, "w") as f:
            f.write("#!/bin/sh\nexit 1\n")
        os.chmod(core, 0o755)
    else:
        run("go", "build", "-ldflags", f"-X {CONFIG_PKG}={version}", "-o", core, "./cmd/core", cwd=os.path.join(ROOT, "services", "core"))
    with open(os.path.join(web, "server.js"), "w") as f:
        f.write('require("node:http").createServer((q,s)=>s.end("web")).listen(process.env.PORT,"127.0.0.1")\n')
    shutil.copy(os.path.join(ROOT, "deploy", "server", "gateway.mjs"), stage)
    with open(os.path.join(stage, "VERSION"), "w") as f:
        f.write(version + "\n")
    unsigned = os.path.join(work, f"unsigned-{version}.tar.gz")
    run("tar", "-C", os.path.dirname(stage), "-czf", unsigned, "orbit-server", env=dict(os.environ, COPYFILE_DISABLE="1"))
    out = os.path.join(work, "out-" + version)
    run("go", "run", "./cmd/release", "seal", "--key", key, "--bundle", unsigned, "--out", out, "--os", GOOS, "--arch", GOARCH, cwd=os.path.join(ROOT, "services", "agent"))
    name = f"orbit-server-{GOOS}-{GOARCH}"
    return stage, os.path.join(out, name + ".release.json"), os.path.join(out, name + ".tar.gz")


def fake_github(assets, version):
    class Handler(http.server.BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass

        def do_GET(self):
            base = f"http://127.0.0.1:{self.server.server_port}"
            if self.headers.get("Authorization") != "Bearer e2e-token":
                self.send_response(401)
                self.end_headers()
                return
            if self.path.startswith("/repos/owner/orbit/releases"):
                body = json.dumps([{"tag_name": "v" + version, "body": "notes", "assets": [{"name": os.path.basename(p), "url": f"{base}/asset/{i}"} for i, p in enumerate(assets)]}]).encode()
            else:
                with open(assets[int(self.path.rsplit("/", 1)[1])], "rb") as f:
                    body = f.read()
            self.send_response(200)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

    srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    return f"http://127.0.0.1:{srv.server_port}"


def main():
    work = tempfile.mkdtemp(prefix="orbit-e2e-update-")
    print("working in", work)
    base, data = os.path.join(work, "base"), os.path.join(work, "data")
    os.makedirs(os.path.join(base, "versions"))
    os.makedirs(os.path.join(data, "releases"))
    key = os.path.join(work, "release.key")
    run("go", "run", "./cmd/release", "keygen", "--key", key, cwd=os.path.join(ROOT, "services", "agent"))
    public = open(key + ".pub").read().strip()

    print("building three releases")
    old_stage, _, _ = build_release(work, key, "0.7.0")
    _, good_desc, good_bundle = build_release(work, key, "0.7.1")
    _, bad_desc, bad_bundle = build_release(work, key, "0.7.2", broken=True)

    # The installed state: version 0.7.0 behind the app link.
    installed = os.path.join(base, "versions", "0.7.0")
    shutil.copytree(old_stage, installed)
    app = os.path.join(base, "app")
    os.symlink(installed, app)
    with open(os.path.join(data, "update.pub"), "w") as f:
        f.write(public + "\n")

    core_port, web_port, gw_port = free_port(), free_port(), free_port()
    url = f"http://127.0.0.1:{gw_port}"
    node = shutil.which("node")
    core_env = {
        "COMPUTE_HUB_ENV": "development", "COMPUTE_HUB_LISTEN_ADDR": f"127.0.0.1:{core_port}",
        "COMPUTE_HUB_DB_PATH": os.path.join(data, "orbit.db"), "COMPUTE_HUB_ALLOWED_ORIGINS": url,
        "COMPUTE_HUB_COOKIE_SECURE": "false", "COMPUTE_HUB_ADMIN_EMAIL": "e2e@example.com",
        "COMPUTE_HUB_ADMIN_PASSWORD": PASSWORD, "COMPUTE_HUB_UPDATER_UNIT": "orbit-update.service",
        "COMPUTE_HUB_APP_DIR": app, "COMPUTE_HUB_GATEWAY_URL": url,
        "COMPUTE_HUB_GITHUB_API": fake_github([good_desc, good_bundle], "0.7.1"),
    }
    units = {
        "orbit-core": {"cmd": [os.path.join(app, "compute-hub-core")], "env": core_env},
        "orbit-web": {"cmd": [node, os.path.join(app, "web", "apps", "web", "server.js")], "env": {"PORT": str(web_port)}},
        "orbit-gateway": {"cmd": [node, os.path.join(app, "gateway.mjs")], "env": {"ORBIT_PORT": str(gw_port), "ORBIT_CORE_PORT": str(core_port), "ORBIT_WEB_PORT": str(web_port)}},
        "orbit-update": {"cmd": [os.path.join(app, "compute-hub-core"), "apply-update"], "env": core_env},
    }
    with open(os.path.join(base, "units.json"), "w") as f:
        json.dump(units, f)
    bin_dir = os.path.join(work, "bin")
    os.makedirs(bin_dir)
    with open(os.path.join(bin_dir, "systemctl"), "w") as f:
        f.write(FAKE_SYSTEMCTL)
    os.chmod(os.path.join(bin_dir, "systemctl"), 0o755)
    os.environ["PATH"] = bin_dir + os.pathsep + os.environ["PATH"]
    os.environ["FAKE_BASE"] = base

    agent_proc = None
    try:
        run("systemctl", "--user", "start", "orbit-core", "orbit-web", "orbit-gateway")
        api = Client(url)
        wait("server 0.7.0 is up", lambda: api.call("GET", "/healthz")[1].get("version") == "0.7.0", 30)
        status, _ = api.call("POST", "/api/v1/auth/login", {"email": "e2e@example.com", "password": PASSWORD})
        check("sign in", status == 200, status)

        # An installed agent that trusts the release key.
        agent_dir = os.path.join(work, "device")
        os.makedirs(agent_dir)
        agent_bin = os.path.join(agent_dir, "compute-hub-agent")
        shutil.copy(os.path.join(installed, "releases", f"{GOOS}-{GOARCH}", "compute-hub-agent"), agent_bin)
        cfg = os.path.join(agent_dir, "agent.json")
        token = api.call("POST", "/api/v1/enrollment-tokens", {"label": "e2e"})[1]["token"]
        run(agent_bin, "enroll", "--server", url, "--token", token, "--name", "e2e device", "--config", cfg, "--update-key", public)

        def start_agent():
            log = open(os.path.join(work, "agent.log"), "ab")
            return subprocess.Popen([agent_bin, "run", "--config", cfg], stdout=log, stderr=log)

        def overview():
            return api.call("GET", "/api/v1/system/updates")[1]

        def device():
            return overview()["agents"]["devices"][0]

        agent_proc = start_agent()
        wait("agent is online", lambda: device()["online"], 30)
        check("server offers updates", overview()["server"]["installable"], overview()["server"])

        # The device is away while the server is updated.
        agent_proc.send_signal(signal.SIGTERM)
        agent_proc.wait(timeout=20)
        wait("agent is offline", lambda: not device()["online"], 60)

        status, _ = api.call("PUT", "/api/v1/system/updates/source", {"repo": "owner/orbit", "token": "e2e-token", "password": "wrong"})
        check("changing the source needs the password", status == 403, status)
        status, body = api.call("PUT", "/api/v1/system/updates/source", {"repo": "owner/orbit", "token": "e2e-token", "password": PASSWORD})
        check("release source saved, token not echoed", status == 200 and "e2e-token" not in json.dumps(body), body)
        status, body = api.call("POST", "/api/v1/system/updates/check")
        check("release found on GitHub", status == 200 and [r["version"] for r in body["releases"]] == ["0.7.1"], body)
        status, body = api.call("POST", "/api/v1/system/updates/download", {"version": "0.7.1"})
        check("release downloaded and verified", status == 200, body)

        status, body = api.call("POST", "/api/v1/system/updates/install", {"version": "0.7.1", "password": PASSWORD, "confirm": False, "update_agents": True})
        check("install needs confirmation", status == 400, body)
        status, body = api.call("POST", "/api/v1/system/updates/install", {"version": "0.7.1", "password": PASSWORD, "confirm": True, "update_agents": True})
        check("install accepted", status == 202, body)
        wait("server updated to 0.7.1", lambda: api.call("GET", "/healthz")[1].get("version") == "0.7.1" and overview()["server"]["status"]["state"] == "succeeded")
        check("session and data survived", device()["name"] == "e2e device", device())
        check("offline agent is queued", device()["state"] == "queued", device())

        agent_proc = start_agent()
        wait("queued agent update installed after reconnect", lambda: device()["version"] == "0.7.1" and device()["state"] == "succeeded")
        wait("agent confirmed the update", lambda: not os.path.exists(agent_bin + ".old"), 30)

        def upload(desc, bundle):
            boundary, parts = "e2eboundary", b""
            for name, path in (("release", desc), ("bundle", bundle)):
                with open(path, "rb") as f:
                    parts += f'--{boundary}\r\nContent-Disposition: form-data; name="{name}"; filename="x"\r\n\r\n'.encode() + f.read() + b"\r\n"
            return api.call("POST", "/api/v1/system/updates/upload", data=parts + f"--{boundary}--\r\n".encode(), content_type="multipart/form-data; boundary=" + boundary)

        status, body = upload(bad_desc, good_bundle)
        check("bundle that does not match its signature is refused", status == 422, body)
        status, body = upload(good_desc, good_bundle)
        check("same release uploads fine", status == 200, body)
        status, body = api.call("POST", "/api/v1/system/updates/install", {"version": "0.7.1", "password": PASSWORD, "confirm": True, "update_agents": False})
        check("reinstalling or downgrading is refused", status == 409, body)

        status, body = upload(bad_desc, bad_bundle)
        check("broken but signed release uploads", status == 200, body)
        status, body = api.call("POST", "/api/v1/system/updates/install", {"version": "0.7.2", "password": PASSWORD, "confirm": True, "update_agents": True})
        check("install of the broken release accepted", status == 202, body)
        wait("rolled back automatically", lambda: overview()["server"]["status"]["state"] == "rolled_back", 180)
        check("0.7.1 is serving again", api.call("GET", "/healthz")[1].get("version") == "0.7.1")
        check("device and agent release restored", device()["version"] == "0.7.1" and overview()["agents"]["release_version"] == "0.7.1", overview()["agents"])
        print("fleet update test passed")
    finally:
        if agent_proc and agent_proc.poll() is None:
            agent_proc.terminate()
        subprocess.run(["systemctl", "--user", "stop", "orbit-core", "orbit-web", "orbit-gateway"], check=False)


if __name__ == "__main__":
    sys.exit(main())
