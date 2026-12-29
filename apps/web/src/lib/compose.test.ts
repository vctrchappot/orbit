import assert from "node:assert/strict";
import test from "node:test";
import { randomSecret, readCompose } from "./compose.ts";
import { fromInstalled, fromTemplate, joinWords, splitWords, toRequest, toTemplate, withImage, type AppDraft } from "./own-app.ts";

const FILE = `
name: miniflux
x-common: &common
  restart: unless-stopped
services:
  web:
    <<: *common
    image: miniflux/miniflux:latest
    container_name: my_web
    ports: ["127.0.0.1:8085:8080", "53:53/udp"]
    depends_on: { my-db: { condition: service_healthy } }
    environment:
      - DATABASE_URL=postgres://miniflux:\${DB_PASSWORD}@pg_box/miniflux?sslmode=disable
      - ADMIN_PASSWORD=\${ADMIN_PASSWORD:?set it}
      - BASE_URL=\${BASE_URL:-http://localhost}
      - PRICE=5$$
    volumes: [ "./data:/data", "/etc/localtime:/etc/localtime:ro" ]
    command: serve --title "My feeds"
  my-db:
    image: postgres:17
    container_name: pg_box
    mem_limit: 1.5g
    environment: { POSTGRES_USER: miniflux, POSTGRES_PASSWORD: "\${DB_PASSWORD}", POSTGRES_DB: }
    volumes: [ "db-data:/var/lib/postgresql/data" ]
    healthcheck: { test: ["CMD-SHELL", "pg_isready -U miniflux || exit 1"] }
volumes: { db-data: }
`;
const digest = `@sha256:${"a".repeat(64)}`;
const looked = (d: AppDraft) => d.containers.reduce((x, c) => withImage(x, c.id, { image: `docker.io/x/${c.name}${digest}`, user: "", root: true, ports: [5432, 9000], volumes: ["/var/lib/postgresql/data"], download_mb: 1 }, false), d);

test("a compose file becomes a request", () => {
  const open = readCompose(FILE);
  assert.deepEqual(open.variables.map((v) => [v.name, v.fallback, v.secret]), [
    ["DB_PASSWORD", "", true], ["ADMIN_PASSWORD", "", true], ["BASE_URL", "http://localhost", false], ["POSTGRES_DB", "", false],
  ]);
  const { draft, notes, problems } = readCompose(FILE, { DB_PASSWORD: "s3cret-one", ADMIN_PASSWORD: "s3cret-two", POSTGRES_DB: "miniflux" });
  assert.deepEqual(problems, []);
  assert.equal(notes.length, 1, notes.join("\n"));
  const req = toRequest(looked(draft), "pw");
  assert.equal(req.name, "Miniflux");
  assert.deepEqual(req.containers.map((c) => c.name), ["my-db", "web"]); // the database first
  const [db, web] = req.containers;
  assert.deepEqual(db.env, { POSTGRES_USER: "miniflux", POSTGRES_DB: "miniflux" });
  assert.equal(db.memory_mb, 1536);
  assert.equal(db.user, 1000);
  assert.deepEqual(db.health, { command: ["pg_isready", "-U", "miniflux"] });
  assert.deepEqual(db.volumes, [{ name: "dbdata", path: "/var/lib/postgresql/data" }]);
  assert.deepEqual(db.ports, []);
  assert.deepEqual(web.args, ["serve", "--title", "My feeds"]);
  assert.deepEqual(web.env, { BASE_URL: "http://localhost" });
  const secret = (c: typeof web, env: string) => req.secrets![c.secrets!.find((s) => s.env === env)!.name];
  assert.equal(secret(db, "POSTGRES_PASSWORD"), "s3cret-one");
  assert.equal(secret(web, "DATABASE_URL"), "postgres://miniflux:s3cret-one@my-db/miniflux?sslmode=disable");
  assert.equal(secret(web, "PRICE"), "5$"); // a character that a setting may not have
  assert.deepEqual(req.access, [
    { name: "Web page", container: "web", container_port: 8080, port: 8085, web: true },
    { name: "UDP port 53", container: "web", container_port: 53, port: 8053, web: false, protocol: "udp" },
  ]);
  assert.deepEqual(web.ports, [{ container: 8080 }, { container: 53, protocol: "udp" }]);
  assert.ok(!JSON.stringify({ ...req, secrets: {} }).includes("s3cret"));
});

test("equal secrets are one", () => {
  const { draft } = readCompose("services: { a: { image: a, environment: { DB_PASSWORD: same } }, b: { image: b, environment: { DB_PASSWORD: same } } }");
  const req = toRequest(looked(draft), "pw");
  assert.deepEqual(Object.values(req.secrets!), ["same"]);
  assert.deepEqual(req.containers[0].secrets, req.containers[1].secrets);
});

test("what Orbit does not do is said", () => {
  for (const [part, word] of [
    ["privileged: true", "privileged"], ["network_mode: host", "network"], ["cap_add: [NET_ADMIN]", "NET_ADMIN"], ["devices: ['/dev/dri']", "hardware"],
    ["volumes: ['/var/run/docker.sock:/var/run/docker.sock']", "control all containers"], ["volumes: ['./nginx.conf:/etc/nginx/nginx.conf:ro']", "nginx.conf"],
    ["entrypoint: sh", "entrypoint"], ["pid: host", "processes"],
  ]) {
    const { problems } = readCompose(`services:\n  a:\n    image: x\n    ${part}\n`);
    assert.ok(problems.length === 1 && problems[0].includes(word), `${part}: ${problems.join()}`);
  }
  assert.match(readCompose("services: { a: { build: . } }").problems[0], /source code/);
  for (const bad of ["", "a: [", "services: {}", "hello"]) assert.throws(() => readCompose(bad), Error, bad);
});

test("circles in depends_on end", () => {
  const { draft } = readCompose("services: { a: { image: a, depends_on: [b] }, b: { image: b, depends_on: [a] } }");
  assert.equal(draft.containers.length, 2);
});

test("changing keeps secrets, names and folders", () => {
  const { draft } = readCompose(FILE, { DB_PASSWORD: "one", ADMIN_PASSWORD: "two" });
  const first = toRequest(looked(draft), "pw");
  const again = fromInstalled(first.name, first.containers, first.access!);
  const same = toRequest(again, "pw");
  assert.deepEqual(same.secrets, {});
  assert.deepEqual(same.containers, first.containers);
  assert.deepEqual(same.access, first.access);
  again.containers[0].settings.push({ id: "new", env: "POSTGRES_PASSWORD_2", kind: "secret", value: "" });
  const more = toRequest(again, "pw");
  assert.equal(Object.keys(more.secrets!).length, 1);
  assert.ok(!Object.keys(first.secrets!).includes(Object.keys(more.secrets!)[0]));
});

test("root is only used when a person allows it", () => {
  const { draft, notes } = readCompose("services: { a: { image: a, user: root } }");
  assert.match(notes[0], /allow it below/);
  const ready = looked(draft);
  assert.equal(toRequest(ready, "pw").containers[0].root, undefined);
  ready.containers[0].asRoot = true;
  ready.containers[0].user = "1000";
  const [c] = toRequest(ready, "pw").containers;
  assert.deepEqual([c.root, c.user], [true, 0]);
  assert.equal(fromInstalled("A", [c], []).containers[0].asRoot, true);
});

test("how a program starts and stops", () => {
  const read = (part: string) => {
    const { draft, notes } = readCompose(`services: { a: { image: a, ${part} } }`);
    return { c: toRequest(looked(draft), "pw").containers[0], notes };
  };
  const game = read('restart: "on-failure:5", stop_signal: INT, stop_grace_period: 1m30s, pids_limit: 4000, healthcheck: { test: [CMD, check], interval: 20s, start_period: 10m }').c;
  assert.deepEqual([game.restart, game.stop_signal, game.stop_seconds, game.pids], ["on-failure", "SIGINT", 90, 4000]);
  assert.deepEqual(game.health, { command: ["check"], interval_seconds: 20, start_seconds: 600 });
  assert.equal(read("restart: no").c.restart, "no");
  assert.equal(read("restart: unless-stopped").c.restart, undefined);
  assert.equal(read("tty: true").c.stop_seconds, 30);
  const odd = read("stop_signal: SIGKILL, stop_grace_period: 1h");
  assert.deepEqual([odd.c.stop_signal, odd.c.stop_seconds, odd.notes.length], [undefined, 300, 2]);
  // Changing something else keeps all of it.
  assert.deepEqual(toRequest(fromInstalled("A", [game], []), "pw").containers[0], game);
});

test("a template asks for its secrets again", () => {
  const { draft } = readCompose(FILE, { DB_PASSWORD: "one-secret", ADMIN_PASSWORD: "two-secret" });
  const ready = looked(draft);
  ready.containers[0].tag = "17";
  const saved = toTemplate(ready);
  assert.ok(!JSON.stringify(saved).includes("-secret"));
  const again = fromTemplate({ name: "Mine", ...saved });
  assert.deepEqual(again.containers.map((c) => [c.typed, c.image]), [["docker.io/x/my-db:17", ""], [`docker.io/x/web${digest}`, ""]]);
  const req = toRequest(looked(again), "pw");
  assert.deepEqual(Object.values(req.secrets!), ["", "", "", ""]); // Orbit makes them up
  assert.deepEqual(req.access, saved.access);
  assert.deepEqual(req.containers[1].secrets!.find((s) => s.env === "DATABASE_URL"), saved.containers[1].secrets!.find((s) => s.env === "DATABASE_URL"));
});

test("words", () => {
  for (const words of [["a", "b c", ""], ['say "hi"', "it's", "\\ \"x"], []]) assert.deepEqual(splitWords(joinWords(words)), words);
  assert.deepEqual(splitWords(`a 'b "c' d\\ e`), ["a", 'b "c', "d e"]);
  assert.match(randomSecret(), /^[0-9a-f]{40}$/);
});

test("the form says what is missing", () => {
  const { draft } = readCompose("services: { a: { image: a } }");
  assert.throws(() => toRequest(draft, "pw"), /not found yet/);
  const ready = looked(draft);
  ready.containers[0].memory = "much";
  assert.throws(() => toRequest(ready, "pw"), /memory/);
});

test("ports of a compose file", () => {
  const ports = (list: string) => {
    const { draft, notes } = readCompose(`services: { a: { image: a, ports: ${list} } }`);
    return { open: draft.containers[0].openings.map((o) => `${o.container}>${o.port}${o.udp ? "/udp" : ""}${o.web ? " web" : ""}`), notes };
  };
  assert.deepEqual(ports('["27015:27015/tcp", "27015:27015/udp"]').open, ["27015>27015", "27015>27015/udp"]);
  assert.deepEqual(ports('["7777-7778:7777-7778/udp", "8080:80"]').open, ["7777>7777/udp", "7778>7778/udp", "80>8080 web"]);
  assert.deepEqual(ports('["9000-9001:7000-7001/udp"]').open, ["7000>9000/udp", "7001>9001/udp"]);
  assert.deepEqual(ports("[{ target: 34197, published: 34197, protocol: udp }]").open, ["34197>34197/udp"]);
  assert.deepEqual(ports('["[::1]:5000:5000/udp", "192.168.1.2:6000:6000/udp"]').open, ["5000>5000/udp", "6000>6000/udp"]);
  for (const bad of ['["40000-50000:40000-50000/udp"]', '["1/sctp"]', '["9-2/udp"]', '["70000/udp"]']) {
    const { open, notes } = ports(bad);
    assert.deepEqual([open.length, notes.length], [0, 1], bad);
  }
  const many = ports('["7000-7015/udp", "8000-8015/udp"]');
  assert.deepEqual([many.open.length, many.notes.length], [20, 1]);
});

test("an image suggests its UDP ports and remembers its version", () => {
  const { draft } = readCompose("services: { a: { image: a } }");
  const id = draft.containers[0].id;
  const ready = withImage(draft, id, { image: `docker.io/x/a${digest}`, tag: "1.2", user: "1000", root: false, ports: [80, 27015], udp_ports: [27015], volumes: [], download_mb: 1 });
  assert.deepEqual(ready.containers[0].openings.map((o) => [o.container, o.udp, o.web]), [["80", false, true], ["27015", false, false], ["27015", true, false]]);
  const req = toRequest(ready, "pw");
  assert.equal(req.containers[0].tag, "1.2");
  assert.deepEqual(req.containers[0].ports, [{ container: 80 }, { container: 27015 }, { container: 27015, protocol: "udp" }]);
  const again = toRequest(fromInstalled(req.name, req.containers, req.access!), "pw");
  assert.deepEqual([again.containers, again.access], [req.containers, req.access]);
});
