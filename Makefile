.PHONY: e2e e2e-service e2e-update dist-server dist-server-unsigned seal-serverrelease-key release-agent test test-go test-js build build-core build-agent build-mcp build-agent-all dist-agent build-web typecheck vet-agent-cross dev

VERSION := $(shell cat VERSION)
AGENT_LDFLAGS := -s -w -X github.com/vctr/compute-hub/services/agent/internal/client.AgentVersion=$(VERSION)
HELPER_LDFLAGS := -s -w -X github.com/vctr/compute-hub/services/agent/internal/helper.Version=$(VERSION)
CORE_LDFLAGS := -s -w -X github.com/vctr/compute-hub/services/core/internal/config.Version=$(VERSION)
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
		GOOS=$$os GOARCH=amd64 go vet ./... && GOOS=$$os GOARCH=amd64 go test -c -o /dev/null ./internal/metrics ./internal/actions ./internal/config ./internal/gpu ./internal/power ./internal/pause ./internal/services ./internal/files ./internal/update ./internal/ci ./internal/helper ./internal/firewall ./internal/posture ./internal/sshconf ./internal/authkeys ./internal/workloads ./internal/client || exit 1; \
	done

# Real control plane and agent on this machine.
e2e:
	python3 scripts/e2e.py

# The Service API against a real device: rootless Podman, a tailnet and a private registry
# in a throwaway virtual machine (needs Lima).
e2e-service:
	./scripts/e2e-service/run.sh

# A real server update and a failing one with rollback (macOS or Linux).
e2e-update:
	python3 scripts/e2e_update.py

test-js:
	pnpm test

build: build-core build-agent build-cli build-mcp build-web

build-core:
	cd services/core && go build -o ../../bin/compute-hub-core ./cmd/core

build-agent:
	cd $(AGENT_SRC) && go build -o ../../bin/compute-hub-agent ./cmd/agent

build-cli:
	cd $(AGENT_SRC) && go build -o ../../bin/orbit ./cmd/orbit

# The orbit command line for every platform, next to the agent bundles.
CLI_TARGETS := darwin-arm64 darwin-amd64 linux-amd64 linux-arm64 windows-amd64
dist-cli: $(addprefix dist-cli-,$(CLI_TARGETS))

dist-cli-%:
	cd $(AGENT_SRC) && CGO_ENABLED=0 GOOS=$(word 1,$(subst -, ,$*)) GOARCH=$(word 2,$(subst -, ,$*)) \
		go build -trimpath -ldflags '-s -w' -o ../../bin/dist/orbit-cli-$*$(if $(findstring windows,$*),.exe) ./cmd/orbit

build-mcp:
	cd services/mcp && go build -o ../../bin/compute-hub-mcp ./cmd/mcp

# Cross-compiled agents for every managed device class.
#   darwin-arm64  MacBook Pro M4 Pro
#   windows-amd64 Ryzen desktops, HP ZBook Ultra G1a (console CLI + windowless background build)
#   linux-amd64 / linux-arm64  ZBook on Linux, VIVO host, SBCs
# Without cgo, so the result does not depend on the machine that builds it.
build-agent-all:
	cd $(AGENT_SRC) && export CGO_ENABLED=0 && \
	GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags '$(AGENT_LDFLAGS)' -o ../../bin/darwin-arm64/compute-hub-agent ./cmd/agent && \
	GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags '$(AGENT_LDFLAGS)' -o ../../bin/linux-amd64/compute-hub-agent ./cmd/agent && \
	GOOS=linux   GOARCH=arm64 go build -trimpath -ldflags '$(AGENT_LDFLAGS)' -o ../../bin/linux-arm64/compute-hub-agent ./cmd/agent && \
	GOOS=windows GOARCH=amd64 go build -trimpath -ldflags '$(AGENT_LDFLAGS)' -o ../../bin/windows-amd64/compute-hub-agent.exe ./cmd/agent && \
	GOOS=windows GOARCH=amd64 go build -trimpath -ldflags '$(AGENT_LDFLAGS) -H=windowsgui' -o ../../bin/windows-amd64/compute-hub-agentw.exe ./cmd/agent
	$(MAKE) build-helper-all

# The optional privileged helper. It is never part of an agent bundle.
build-helper-all:
	cd $(AGENT_SRC) && export CGO_ENABLED=0 && \
	GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags '$(HELPER_LDFLAGS)' -o ../../bin/darwin-arm64/orbit-helper ./cmd/helper && \
	GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags '$(HELPER_LDFLAGS)' -o ../../bin/linux-amd64/orbit-helper ./cmd/helper && \
	GOOS=linux   GOARCH=arm64 go build -trimpath -ldflags '$(HELPER_LDFLAGS)' -o ../../bin/linux-arm64/orbit-helper ./cmd/helper && \
	GOOS=windows GOARCH=amd64 go build -trimpath -ldflags '$(HELPER_LDFLAGS)' -o ../../bin/windows-amd64/orbit-helper.exe ./cmd/helper

# Signed self-updates. Run on your build machine: the private key stays there.
RELEASE_DIR ?= $(CURDIR)/data/releases

release-key:
	cd $(AGENT_SRC) && go run ./cmd/release keygen --key "$(RELEASE_KEY)"

release-agent: build-agent-all
	cd $(AGENT_SRC) && go run ./cmd/release sign --key "$(RELEASE_KEY)" --bin ../../bin --out "$(RELEASE_DIR)"

# Everything the Linux server needs: control plane, web app, gateway, installer
# and a signed agent release. The server only needs Node.js and Tailscale.
RELEASE_KEY ?= $(HOME)/.config/compute-hub/release.key
UNSIGNED_BUNDLE := bin/unsigned/orbit-server-linux-amd64.tar.gz

# Staged in a fresh temporary directory, so no earlier output can leak in.
# The image library (sharp) is left out: it is native to the build machine and unused.
dist-server-unsigned: build-agent-all
	pnpm install --frozen-lockfile
	env -u NEXT_PUBLIC_CORE_WS_URL -u COMPUTE_HUB_CORE_URL pnpm build
	set -e; stage="$$(mktemp -d)"; out="$$stage/orbit-server"; \
	for p in darwin-arm64 linux-amd64 linux-arm64 windows-amd64; do mkdir -p "$$out/releases/$$p"; cp bin/$$p/compute-hub-agent* "$$out/releases/$$p/"; mkdir -p "$$out/releases/helper/$$p"; cp bin/$$p/orbit-helper* "$$out/releases/helper/$$p/"; done; \
	(cd services/core && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags '$(CORE_LDFLAGS)' -o "$$out/compute-hub-core" ./cmd/core); \
	cp -R apps/web/.next/standalone "$$out/web"; \
	cp -R apps/web/.next/static "$$out/web/apps/web/.next/static"; \
	cp -R apps/web/public "$$out/web/apps/web/public"; \
	cp deploy/server/install.sh deploy/server/gateway.mjs VERSION "$$out/"; \
	mkdir -p $(dir $(UNSIGNED_BUNDLE)); \
	COPYFILE_DISABLE=1 tar --exclude='sharp*' --exclude='@img*' -C "$$stage" -czf $(UNSIGNED_BUNDLE) orbit-server

# Signs on the machine that holds the key: bin/orbit-server-*.tar.gz plus the
# .release.json the dashboard needs to verify an update.
seal-server:
	cd $(AGENT_SRC) && go run ./cmd/release seal --key "$(RELEASE_KEY)" --bundle "$(CURDIR)/$(UNSIGNED_BUNDLE)" --out "$(CURDIR)/bin"

dist-server:
	test -f "$(RELEASE_KEY)" || $(MAKE) release-key
	$(MAKE) dist-server-unsigned seal-server
	@ls -lh bin/orbit-server-linux-amd64.*
	@echo "Agent update key (public): $$(cat '$(RELEASE_KEY).pub')"

publish-release:
	RELEASE_KEY="$(RELEASE_KEY)" ./scripts/publish-release.sh "$(TAG)"

# Self-contained bundles to copy onto a device (e.g. over Tailscale/Taildrop).
dist-agent: build-agent-all
	rm -rf bin/dist && mkdir -p bin/dist
	cp scripts/install-agent-windows.ps1 bin/windows-amd64/
	cd bin/windows-amd64 && zip -q -X ../dist/compute-hub-agent-windows-amd64.zip compute-hub-agent.exe compute-hub-agentw.exe install-agent-windows.ps1
	for arch in amd64 arm64; do \
		cp scripts/install-agent-linux.sh bin/linux-$$arch/ && \
		tar -C bin/linux-$$arch -czf bin/dist/compute-hub-agent-linux-$$arch.tar.gz compute-hub-agent install-agent-linux.sh || exit 1; \
	done
	$(MAKE) dist-cli
	cd bin/dist && shasum -a 256 * > SHA256SUMS
	@echo "Bundles written to bin/dist:" && ls -lh bin/dist

build-web:
	pnpm build

typecheck:
	pnpm typecheck

dev:
	./scripts/dev.sh
