// Single loopback entry point for Tailscale Serve: /api and health checks go to
// the control plane (including WebSockets), everything else to the web app.
import http from "node:http";
import net from "node:net";

const PORT = Number(process.env.ORBIT_PORT || 8443);
const CORE = Number(process.env.ORBIT_CORE_PORT || 8080);
const WEB = Number(process.env.ORBIT_WEB_PORT || 3000);

const target = (url) => (/^\/(api\/|healthz$|readyz$)/.test(url.split("?")[0]) ? CORE : WEB);

const server = http.createServer((req, res) => {
  const upstream = http.request(
    { host: "127.0.0.1", port: target(req.url), method: req.method, path: req.url, headers: req.headers },
    (up) => {
      res.writeHead(up.statusCode, up.headers);
      up.pipe(res);
    }
  );
  upstream.on("error", () => {
    if (!res.headersSent) res.writeHead(502, { "content-type": "text/plain" });
    res.end("Orbit is starting or unavailable");
  });
  res.on("close", () => upstream.destroy());
  req.pipe(upstream);
});

// Only the control plane speaks WebSocket. Pipe the raw connection through.
server.on("upgrade", (req, socket, head) => {
  socket.on("error", () => socket.destroy());
  if (target(req.url) !== CORE) return socket.destroy();
  const up = net.connect(CORE, "127.0.0.1", () => {
    let raw = `${req.method} ${req.url} HTTP/1.1\r\n`;
    for (let i = 0; i < req.rawHeaders.length; i += 2) raw += `${req.rawHeaders[i]}: ${req.rawHeaders[i + 1]}\r\n`;
    up.write(raw + "\r\n");
    if (head.length) up.write(head);
    socket.pipe(up).pipe(socket);
  });
  up.on("error", () => socket.destroy());
  socket.on("close", () => up.destroy());
});

// Agent and terminal connections are long lived.
server.requestTimeout = 0;
server.listen(PORT, "127.0.0.1", () => console.log(`Orbit gateway on http://127.0.0.1:${PORT}`));
