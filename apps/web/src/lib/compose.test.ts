import assert from "node:assert/strict";
import test from "node:test";
import { randomSecret, readCompose } from "./compose.ts";
import { fromInstalled, joinWords, splitWords, toRequest, withImage, type AppDraft } from "./own-app.ts";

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
  assert.equal(notes.length, 2, notes.join("\n"));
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
  assert.deepEqual(req.access, [{ name: "Web page", container: "web", container_port: 8080, port: 8085, web: true }]);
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
