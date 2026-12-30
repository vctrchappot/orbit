#!/usr/bin/env python3
"""What another system does with the Service API, against a real Orbit: see run.sh."""
import contextlib
import hashlib
import http.cookiejar
import json
import os
import pathlib
import shutil
import sqlite3
import subprocess
import sys
import time
import urllib.error
import urllib.request

HERE = pathlib.Path(__file__).resolve().parent
HOME = pathlib.Path.home()
BASE = "http://127.0.0.1:8085"
PASSWORD = "e2e-password-123456"
SECRET = "game-secret-e2e-4711"
REGISTRY = "registry.orbit-e2e.net"
REGISTRY_PASSWORD = "registry-password-e2e"
PLAYER = ["sudo", "ip", "netns", "exec", "player"]
AGENT = HOME / ".local/bin/compute-hub-agent"
DB = HOME / "e2e-data/orbit.db"
started = time.time()


def run(*args, check=True, **more):
    done = subprocess.run([str(a) for a in args], capture_output=True, text=True, **more)
    if check and done.returncode:
        raise AssertionError(f"{args}: {done.stdout[-1500:]}{done.stderr[-1500:]}")
    return done.stdout.strip()


def ok(condition, what, got=""):
    if not condition:
        raise AssertionError(f"FAILED: {what} {got}")
    print(f"{time.time() - started:6.1f}s  ok  {what}", flush=True)


def wait(what, fn, seconds=60):
    end, last = time.time() + seconds, None
    while time.time() < end:
        with contextlib.suppress(OSError):
            last = fn()
            if last:
                ok(True, what)
                return last
        time.sleep(0.5)
    raise AssertionError(f"FAILED: {what} (last: {last})")


cookies = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))


def send(opener, url, method, body, headers):
    req = urllib.request.Request(url, method=method, data=None if body is None else json.dumps(body).encode(), headers={"Content-Type": "application/json", **headers})
    try:
        with opener(req, timeout=60) as res:
            raw = res.read()
            return res.status, json.loads(raw) if raw else {}
    except urllib.error.HTTPError as err:
        raw = err.read()
        return err.code, json.loads(raw) if raw[:1] == b"{" else {"raw": raw}


def admin(method, path, body=None, want=None):
    status, out = send(cookies.open, BASE + "/api/v1" + path, method, body, {"Origin": BASE})
    if status >= 300 or want and status != want:
        raise AssertionError(f"{method} {path}: {status} {out}")
    return out


TOKEN = ""


def api(method, path, body=None, headers=None):
    return send(urllib.request.urlopen, BASE + "/api/service/v1" + path, method, body, {"Authorization": "Bearer " + TOKEN, **(headers or {})})


def good(method, path, body=None):
    status, out = api(method, path, body)
    if status >= 300:
        raise AssertionError(f"{method} {path}: {status} {out}")
    return out


def refused(code, method, path, body=None, headers=None):
    status, out = api(method, path, body, headers)
    got = out.get("error", {}).get("code")
    ok(got == code, f"{method} {path.split('?')[0]} is refused with {code}", f"{status} {out}")
    return out["error"]["message"]


def start_core():
    env = {
        "COMPUTE_HUB_LISTEN_ADDR": "127.0.0.1:8085", "COMPUTE_HUB_DB_PATH": str(DB), "COMPUTE_HUB_ADMIN_EMAIL": "e2e@example.com",
        "COMPUTE_HUB_ADMIN_PASSWORD": PASSWORD, "COMPUTE_HUB_COOKIE_SECURE": "false", "COMPUTE_HUB_ALLOWED_ORIGINS": BASE, "COMPUTE_HUB_HEARTBEAT_INTERVAL": "5s",
    }
    run("systemctl", "--user", "reset-failed", "e2e-core", check=False)
    run("systemd-run", "--user", "--unit", "e2e-core", *[f"--setenv={k}={v}" for k, v in env.items()], HERE / "core")


def clean():
    """Takes away what an earlier run left."""
    if AGENT.exists():
        run(AGENT, "workloads", "remove", "--delete-data", check=False, input="yes\n")
    run("systemctl", "--user", "stop", "compute-hub-agent", "e2e-core", check=False)
    run("tailscale", "serve", "reset", check=False)
    shutil.rmtree(DB.parent, ignore_errors=True)
    shutil.rmtree(HOME / ".config/compute-hub", ignore_errors=True)


def set_up():
    clean()
    start_core()
    wait("core answers", lambda: send(cookies.open, BASE + "/api/v1/auth/status", "GET", None, {})[0] == 200)
    admin("POST", "/auth/login", {"email": "e2e@example.com", "password": PASSWORD})
    AGENT.parent.mkdir(parents=True, exist_ok=True)
    shutil.copy(HERE / "compute-hub-agent", AGENT)
    token = admin("POST", "/enrollment-tokens", {"label": "e2e"})["token"]
    config = HOME / ".config/compute-hub/agent.json"
    run(AGENT, "enroll", "--server", BASE, "--token", token, "--name", "server", "--config", config)
    unit = HOME / ".config/systemd/user/compute-hub-agent.service"
    unit.parent.mkdir(parents=True, exist_ok=True)
    unit.write_text(f"[Service]\nExecStart={AGENT} run --config {config}\nRestart=always\nRestartSec=2\nNoNewPrivileges=true\n[Install]\nWantedBy=default.target\n")
    run("systemctl", "--user", "daemon-reload")
    run("systemctl", "--user", "enable", "--now", "compute-hub-agent")
    device = wait("the device is online", lambda: next((d for d in admin("GET", "/devices")["devices"] if d["status"] == "online"), None))["id"]
    setup = admin("POST", f"/devices/{device}/workloads/setup")["token"]
    run(AGENT, "workloads", "setup", "--token", setup, "--memory", "2048", "--allow-own-images")
    wait("both agents are ready", lambda: "udp" in (admin("GET", f"/devices/{device}/workloads")["account"].get("features") or []), 90)
    return device


def spec(version, image):
    return {
        "name": "Echo game", "version": version,
        "containers": [{
            "name": "server", "image": f"{REGISTRY}/team/game@{(HERE / ('digest-' + image)).read_text().strip()}", "tag": image, "user": 1000,
            "secrets": [{"env": "PASSWORD", "name": "password"}], "resources": {"memory_mb": 128, "cpus": 0.5, "pids": 64},
            "health": {"command": ["/program", "check"], "interval_seconds": 5, "start_seconds": 20},
            "volumes": [{"name": "data", "path": "/data"}], "ports": [{"port": 27015}, {"port": 27015, "protocol": "udp"}], "stop_seconds": 2,
        }],
        "endpoints": [{"name": "Console", "container": "server", "container_port": 27015, "port": 27015},
                      {"name": "Game", "container": "server", "container_port": 27015, "port": 27015, "protocol": "udp"}],
        "parameters": [{"key": "title", "container": "server", "env": "TITLE", "type": "string", "pattern": "[a-z]{1,20}", "required": True}],
    }


ASK = """
import socket, sys
kind, ip, port, text = sys.argv[1], sys.argv[2], int(sys.argv[3]), sys.argv[4].encode()
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM if kind == "udp" else socket.SOCK_STREAM)
s.settimeout(3)
s.connect((ip, port))
s.send(text)
print(s.recv(1500).decode())
"""


def play(kind, ip, port, text="show"):
    """Asks the game from the other device of the tailnet."""
    raw = run(*PLAYER, "python3", "-c", ASK, kind, ip, port, text, check=False)
    return dict(p.split("=", 1) for p in raw.split()) if "=" in raw else {}


def scenario(device):
    global TOKEN
    server_ip = run("tailscale", "ip", "-4")
    player_ip = run("sudo", "tailscale", "--socket=/run/player-tailscale.sock", "ip", "-4")

    # ---- who may call, and from where
    account = {"name": "Panel", "scopes": admin("GET", "/service-accounts")["available_scopes"], "networks": ["127.0.0.1"], "devices": [device],
               "quota": {"workloads": 2, "memory_mb": 512, "cpus": 2, "pids": 256, "ports": 4, "data_mb": 500, "backups": 3}, "password": PASSWORD}
    made = admin("POST", "/service-accounts", account, 201)["account"]["id"]
    TOKEN = admin("POST", f"/service-accounts/{made}/credentials", {"expires_in_days": 1, "password": PASSWORD}, 201)["token"]
    refused("service_api_disabled", "GET", "/service")
    admin("PUT", "/service-accounts/enabled", {"enabled": True, "password": PASSWORD})
    ok(good("GET", "/service")["api_version"].startswith("1."), "the API answers on this server")

    run("tailscale", "serve", "--bg", "--http=80", "8085")
    name = json.loads(run("tailscale", "status", "--json"))["Self"]["DNSName"].rstrip(".")

    def from_player():
        raw = run(*PLAYER, "curl", "-sS", "--max-time", "10", "--resolve", f"{name}:80:{server_ip}", "-H", f"Authorization: Bearer {TOKEN}", "-H", "X-Forwarded-For: 127.0.0.1",
                  f"http://{name}/api/service/v1/service", check=False)
        return json.loads(raw) if raw.startswith("{") else {"raw": raw}

    got = wait("the other device of the tailnet gets through to Orbit", lambda: (lambda a: a if "raw" not in a else None)(from_player()), 60)
    ok(got.get("error", {}).get("code") == "network_denied", "another device of the tailnet is refused, also when it claims to be this server", got)
    admin("PUT", f"/service-accounts/{made}", {**account, "networks": ["127.0.0.1", player_ip]})
    got = from_player()
    ok(got.get("account", {}).get("name") == "Panel", "it gets in once its address was allowed", got)

    # ---- blueprint, private registry, placement
    node = good("GET", "/nodes")["nodes"][0]
    ok(node["status"] == "ready" and {"udp", "updates", "registries", "lifecycle"} <= set(node["features"]), "the node says what it can do", node)
    blueprints = {}
    for image in ("one", "two", "broken"):
        blueprints[image] = good("POST", "/blueprints", spec(image, image))["blueprint"]["id"]
    deployment = {"reference": "customer-1", "name": "Game", "blueprint_id": blueprints["one"], "parameters": {"title": "arena"}, "secrets": {"password": SECRET}, "backup_hour": None}
    refused("blueprint_not_approved", "POST", "/workloads", deployment)
    for b in blueprints.values():
        admin("POST", f"/service-blueprints/{b}/decision", {"decision": "approved", "password": PASSWORD}, 204)
    place = good("POST", "/placements", {"blueprint_id": blueprints["one"]})["placements"][0]
    ok(not place["fits"], "without a login the private image is not found: " + place.get("reason", ""), place)
    login = f"/nodes/{device}/registries/{REGISTRY}"
    refused("refused_by_node", "PUT", login, {"username": "robot", "password": "wrong"})
    good("PUT", login, {"username": "robot", "password": REGISTRY_PASSWORD})
    place = good("POST", "/placements", {"blueprint_id": blueprints["one"]})["placements"][0]
    ok(place["fits"] and place["recommended"], "with the login the node fits", place)

    # ---- deployment, UDP and TCP, the secret
    w = good("POST", "/workloads", deployment)["workload"]
    path = "/workloads/" + w["id"]
    ok(good("POST", "/workloads", deployment)["workload"]["id"] == w["id"], "deploying again changes nothing")

    def show():
        return good("GET", path)["workload"]

    def until(what, fn, seconds=90):
        def check():
            v = show()
            return v if fn(v) else None
        try:
            return wait(what, check, seconds)
        except AssertionError as err:
            raise AssertionError(f"{err}: {show()}") from None

    def running(what, seconds=90):
        return until(what, lambda v: v["state"] == "running" and all(e["open"] for e in v["endpoints"]), seconds)

    v = running("it runs and both ways in are open")
    port = v["endpoints"][1]["port"]
    got = wait("a player reaches it over UDP", lambda: play("udp", server_ip, port, "add"), 20)
    ok(got == {"version": "one", "number": "1", "title": "arena", "secret": hashlib.sha256(SECRET.encode()).hexdigest()}, "with its parameter, its secret and its data", got)
    ok(play("tcp", server_ip, v["endpoints"][0]["port"])["number"] == "1", "and over TCP")
    ok("ready, version one" in " ".join(good("GET", path + "/logs")["lines"]), "the log arrives")
    until("what it uses arrives", lambda v: v["usage"], 60)
    good("GET", path + "/metrics?range=1h")

    # ---- revisions and quota
    refused("revision_mismatch", "POST", path + "/stop", {"confirm": True}, {"If-Match": "99"})
    refused("quota_exceeded", "POST", "/workloads", {**deployment, "reference": "customer-2", "resources": {"server": {"memory_mb": 1024}}})

    # ---- nobody watches: core and the calling system are gone
    run("systemctl", "--user", "stop", "e2e-core")
    ok(play("udp", server_ip, port, "add")["number"] == "2", "the game goes on while Orbit is off")
    pid = run("sudo", "pgrep", "-n", "-f", "^/program$")
    run("sudo", "kill", "-9", pid)
    wait("it starts again by itself after a crash, still without Orbit", lambda: play("udp", server_ip, port).get("number") == "2", 60)
    start_core()
    wait("Orbit is back", lambda: api("GET", "/service")[0] == 200)
    running("and finds it running")

    # ---- backup and restore
    good("POST", path + "/backups", {"confirm": True})
    backup = wait("the backup is there", lambda: next((b for b in good("GET", path + "/backups")["backups"] if b["kind"] == "manual"), None), 60)["id"]
    running("it runs again")
    wait("players are back", lambda: play("udp", server_ip, port, "add").get("number") == "3", 20)
    good("POST", f"{path}/backups/{backup}/test")
    wait("a copy started from the backup", lambda: next((b for b in good("GET", path + "/backups")["backups"] if b["id"] == backup and b.get("tested_at")), None), 90)
    good("POST", f"{path}/backups/{backup}/restore", {"confirm": True})
    wait("the older data is back", lambda: play("udp", server_ip, port).get("number") == "2", 90)
    running("after the restore it runs")

    # ---- update, broken update, way back
    good("POST", path + "/update", {"blueprint_id": blueprints["two"], "confirm": True})
    v = until("the update succeeded", lambda v: not v["update"]["in_progress"] and v["update"].get("last", {}).get("succeeded"), 120)
    ok(v["blueprint_id"] == blueprints["two"], "the workload belongs to the new blueprint")
    wait("the new version has the data", lambda: play("udp", server_ip, port, "show") == {**got, "version": "two", "number": "2"}, 30)
    running("it runs")
    good("POST", path + "/update", {"blueprint_id": blueprints["broken"], "confirm": True})
    refused("busy", "POST", path + "/restart", {"confirm": True})
    v = until("the broken update was undone", lambda v: not v["update"]["in_progress"] and v["update"]["last"]["succeeded"] is False, 400)
    ok(v["blueprint_id"] == blueprints["two"], "the old blueprint counts again: " + v["update"]["last"].get("message", ""))
    wait("with the old program and the data that the broken one had spoiled", lambda: play("udp", server_ip, port) == {**got, "version": "two", "number": "2"}, 60)
    v = running("it runs")
    back = next(p for p in v["previous_versions"] if p["images"]["server"] == spec("one", "one")["containers"][0]["image"])
    good("POST", path + "/rollback", {"version_id": back["id"], "confirm": True})
    until("the way back succeeded", lambda v: not v["update"]["in_progress"] and v["blueprint_id"] == blueprints["one"], 120)
    wait("the first version with today's data", lambda: play("udp", server_ip, port) == {**got, "version": "one", "number": "2"}, 30)
    running("it runs")

    # ---- stop, new secret, remove, bring back, delete
    good("POST", path + "/stop", {"confirm": True})
    until("it stops and its ports close", lambda v: v["state"] == "stopped" and not any(e["open"] for e in v["endpoints"]))
    ok(play("udp", server_ip, port) == {}, "players get no answer")
    good("POST", path + "/start")
    running("it starts")
    good("PUT", path + "/secrets", {"secrets": {"password": "another"}, "confirm": True})
    wait("the new secret arrived", lambda: play("udp", server_ip, port).get("secret") == hashlib.sha256(b"another").hexdigest(), 60)
    running("it runs")
    good("DELETE", path + "?confirm=true")
    wait("it is removed", lambda: api("GET", path)[0] == 404, 60)
    ok([k["reference"] for k in good("GET", "/kept-workloads")["kept_workloads"]] == ["customer-1"], "its data is kept")
    good("POST", f"/kept-workloads/{w['id']}/restore")
    v = running("it is back")
    wait("with its data", lambda: play("udp", server_ip, v["endpoints"][1]["port"]).get("number") == "2", 20)

    # ---- credentials end, workloads do not
    admin("POST", f"/service-accounts/{made}/disable")
    refused("account_disabled", "GET", path)
    ok(play("udp", server_ip, v["endpoints"][1]["port"]).get("number") == "2", "disabling the account stops no game")
    admin("PUT", f"/service-accounts/{made}", account)

    types = {e["type"] for e in good("GET", "/events?limit=200")["events"]}
    ok({"workload.installed", "workload.updated", "workload.update_undone", "workload.restored", "registry.saved", "blueprint.approved"} <= types, "the events tell the story", types)

    # ---- what stays behind
    values = [SECRET, REGISTRY_PASSWORD, TOKEN]
    with sqlite3.connect(DB) as db:
        text = "\n".join(db.iterdump())
    journal = run("sudo", "journalctl", "--no-pager", "-o", "cat", "--since", f"@{int(started)}", "_COMM=core") + run("sudo", "journalctl", "--no-pager", "-o", "cat", "--since", f"@{int(started)}", "_COMM=compute-hub-agen")
    ok("Listening" in journal or "listening" in journal or len(journal) > 200, "the journal was read")
    for value in values:
        ok(value not in text and value not in journal, f"{value[:6]}… is neither in the database nor in the journal")
    good("DELETE", path + "?confirm=true&delete_data=true")
    wait("it is removed for good", lambda: api("GET", path)[0] == 404, 60)
    ok(good("GET", "/kept-workloads")["kept_workloads"] == [], "nothing is kept")
    volumes = run("sudo", "-u", "orbit-workloads", "env", "XDG_RUNTIME_DIR=/run/user/" + run("id", "-u", "orbit-workloads"), "podman", "volume", "ls", "-q", cwd="/")
    ok(volumes == "", "no volume is left on the device", volumes)
    good("DELETE", login + "?confirm=true")
    good("DELETE", "/credential?confirm=true")
    refused("unauthorized", "GET", "/service")


def serve(device):
    """Leaves a real Orbit running for somebody who builds the other side."""
    admin("PUT", "/service-accounts/enabled", {"enabled": True, "password": PASSWORD})
    account = {"name": "Other system", "scopes": admin("GET", "/service-accounts")["available_scopes"], "networks": ["127.0.0.1"], "devices": [device],
               "quota": {"workloads": 10, "memory_mb": 1536, "cpus": 4, "pids": 2048, "ports": 40, "data_mb": 5000, "backups": 5}, "password": PASSWORD}
    made = admin("POST", "/service-accounts", account)["account"]["id"]
    token = admin("POST", f"/service-accounts/{made}/credentials", {"expires_in_days": 7, "password": PASSWORD})["token"]
    print(json.dumps({
        "service_api": BASE + "/api/service/v1", "credential": token, "node_id": device,
        "administrator": {"address": BASE, "email": "e2e@example.com", "password": PASSWORD, "approve": "POST /api/v1/service-blueprints/{id}/decision"},
        "registry": {"host": REGISTRY, "username": "robot", "password": REGISTRY_PASSWORD},
        "images": {v: spec(v, v)["containers"][0]["image"] for v in ("one", "two", "broken")},
        "example_blueprint": spec("one", "one"),
    }, indent=2))


if __name__ == "__main__":
    if "--serve" in sys.argv:
        serve(set_up())
        sys.exit()
    scenario(set_up())
    print(f"\nthe Service API works against a real device ({time.time() - started:.0f} s)")
    if "--keep" not in sys.argv:
        clean()
