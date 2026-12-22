# Local Development

## Prerequisites

- **Go** 1.22+ (tested with 1.27)
- **Node.js** 20+
- **pnpm** 10+

No Docker or CGO toolchain is required for local development (SQLite runs in pure Go via `modernc.org/sqlite`).

## Quick Start

```bash
pnpm install
./scripts/dev.sh
```

`scripts/dev.sh` starts:
1. `services/core` on `http://127.0.0.1:8080` with SQLite DB at `./data/compute-hub.db` and `COMPUTE_HUB_SEED_DEMO=true` (demo devices are clearly tagged `DEMO`).
2. `apps/web` on `http://127.0.0.1:3000`, proxying `/api/*` and `/healthz` to `127.0.0.1:8080`.

On first run, `services/core` logs a one-time **Setup Token** to stdout so you can create your initial admin account directly in the browser (no hardcoded passwords).

## Running Components Manually

### Backend (`services/core`)
```bash
cd services/core
COMPUTE_HUB_ENV=dev \
COMPUTE_HUB_LISTEN_ADDR=127.0.0.1:8080 \
COMPUTE_HUB_DB_PATH=../../data/compute-hub.db \
COMPUTE_HUB_ALLOWED_ORIGINS=http://localhost:3000,http://127.0.0.1:3000 \
COMPUTE_HUB_SEED_DEMO=true \
go run ./cmd/core
```

You can also bootstrap an admin explicitly via CLI:
```bash
cd services/core
go run ./cmd/core bootstrap-admin --db ../../data/compute-hub.db --email you@example.com --name "Owner" --generate
```

### Web Dashboard (`apps/web`)
```bash
pnpm install
pnpm --filter @compute-hub/web dev
```

### Node Agent (`services/agent`)

The same commands work on macOS, Windows (`compute-hub-agent.exe`) and Linux. For Windows/Linux device onboarding see [agent-windows-linux.md](agent-windows-linux.md).

Cross-platform checks and release bundles (run from the repo root on any OS):

```bash
make vet-agent-cross   # go vet + compile tests for darwin, linux, windows
make dist-agent        # bin/dist/compute-hub-agent-{windows-amd64.zip,linux-amd64.tar.gz,linux-arm64.tar.gz} + SHA256SUMS
```

#### macOS
1. Open the dashboard → **Devices** → **Enroll Device** (or open an existing device → **Generate Enrollment Token**).
2. Copy the single-use token and enroll your MacBook:
```bash
cd services/agent
go run ./cmd/agent enroll \
  --server http://127.0.0.1:8080 \
  --token <TOKEN> \
  --config ../../data/agent.json \
  --name "MacBook Pro M4 Pro"
```
3. Run the agent:
```bash
go run ./cmd/agent run --config ../../data/agent.json
```
4. To inspect real host metrics without connecting:
```bash
go run ./cmd/agent metrics
```

To install as a least-privilege per-user LaunchAgent on macOS:
```bash
./scripts/install-agent-macos.sh --server https://vivo.your-tailnet.ts.net --token <TOKEN>
```

## Running Tests

```bash
make test
```

Individual suites:
```bash
cd services/core && go test -race ./...
cd services/agent && go test -race ./...
pnpm typecheck && pnpm build
```
