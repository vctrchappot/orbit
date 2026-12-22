.PHONY: release-key release-agent test test-go test-js build build-core build-agent build-mcp build-agent-all dist-agent build-web typecheck vet-agent-cross dev

AGENT_LDFLAGS := -s -w
AGENT_SRC := services/agent

test: test-go test-js

test-go:
	cd services/core && go test -race -v ./...
	cd services/agent && go test -race -v ./...
	cd services/mcp && go test -race -v ./...
	$(MAKE) vet-agent-cross

# Platform code is behind build tags; vet and compile tests for every target OS.
vet-agent-cross:
	cd $(AGENT_SRC) && for os in darwin linux windows; do \
		GOOS=$$os GOARCH=amd64 go vet ./... && GOOS=$$os GOARCH=amd64 go test -c -o /dev/null ./internal/metrics ./internal/actions ./internal/config ./internal/gpu ./internal/services ./internal/files ./internal/update || exit 1; \
	done

test-js:
	pnpm test

build: build-core build-agent build-mcp build-web

build-core:
	cd services/core && go build -o ../../bin/compute-hub-core ./cmd/core

build-agent:
	cd $(AGENT_SRC) && go build -o ../../bin/compute-hub-agent ./cmd/agent

build-mcp:
	cd services/mcp && go build -o ../../bin/compute-hub-mcp ./cmd/mcp

# Cross-compiled agents for every managed device class.
#   darwin-arm64  MacBook Pro M4 Pro
#   windows-amd64 Ryzen desktops, HP ZBook Ultra G1a (console CLI + windowless background build)
#   linux-amd64 / linux-arm64  ZBook on Linux, VIVO host, SBCs
build-agent-all:
	cd $(AGENT_SRC) && \
	GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags '$(AGENT_LDFLAGS)' -o ../../bin/darwin-arm64/compute-hub-agent ./cmd/agent && \
	GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags '$(AGENT_LDFLAGS)' -o ../../bin/linux-amd64/compute-hub-agent ./cmd/agent && \
	GOOS=linux   GOARCH=arm64 go build -trimpath -ldflags '$(AGENT_LDFLAGS)' -o ../../bin/linux-arm64/compute-hub-agent ./cmd/agent && \
	GOOS=windows GOARCH=amd64 go build -trimpath -ldflags '$(AGENT_LDFLAGS)' -o ../../bin/windows-amd64/compute-hub-agent.exe ./cmd/agent && \
	GOOS=windows GOARCH=amd64 go build -trimpath -ldflags '$(AGENT_LDFLAGS) -H=windowsgui' -o ../../bin/windows-amd64/compute-hub-agentw.exe ./cmd/agent

# Signed self-updates. Run on your build machine: the private key stays there.
RELEASE_DIR ?= $(CURDIR)/data/releases

release-key:
	cd $(AGENT_SRC) && go run ./cmd/release keygen

release-agent: build-agent-all
	cd $(AGENT_SRC) && go run ./cmd/release sign --bin ../../bin --out "$(RELEASE_DIR)"

# Self-contained bundles to copy onto a device (e.g. over Tailscale/Taildrop).
dist-agent: build-agent-all
	rm -rf bin/dist && mkdir -p bin/dist
	cp scripts/install-agent-windows.ps1 bin/windows-amd64/
	cd bin/windows-amd64 && zip -q -X ../dist/compute-hub-agent-windows-amd64.zip compute-hub-agent.exe compute-hub-agentw.exe install-agent-windows.ps1
	for arch in amd64 arm64; do \
		cp scripts/install-agent-linux.sh bin/linux-$$arch/ && \
		tar -C bin/linux-$$arch -czf bin/dist/compute-hub-agent-linux-$$arch.tar.gz compute-hub-agent install-agent-linux.sh || exit 1; \
	done
	cd bin/dist && shasum -a 256 * > SHA256SUMS
	@echo "Bundles written to bin/dist:" && ls -lh bin/dist

build-web:
	pnpm build

typecheck:
	pnpm typecheck

dev:
	./scripts/dev.sh
