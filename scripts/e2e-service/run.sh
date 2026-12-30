#!/usr/bin/env bash
# Tries the Service API for real: a throwaway Linux machine with core, both agents,
# rootless Podman, Tailscale (with Headscale), a private registry with a login and a
# second device of the tailnet. Needs Lima. Keeps the machine for the next run.
#
#   run.sh           the test, about two minutes
#   run.sh --serve   a real Orbit on http://127.0.0.1:8085 to build another system against
#   run.sh --delete  removes the machine
set -euo pipefail

VM="${ORBIT_E2E_VM:-orbit-svc}"
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "${HERE}/../.." && pwd)"

if [[ "${1:-}" == "--delete" ]]; then
  exec limactl delete --force "${VM}"
fi

if ! limactl list --quiet | grep -qx "${VM}"; then
  limactl start --tty=false --name="${VM}" --cpus=4 --memory=4 --disk=20 --mount-none --containerd=none template:ubuntu-26.04
fi

WORK="$(mktemp -d)"
trap 'rm -rf "${WORK}"' EXIT
limactl list --format '{{.Status}}' "${VM}" | grep -qx Running || limactl start --tty=false "${VM}"
ARCH="$(limactl shell --workdir=/ "${VM}" -- uname -m | sed 's/aarch64/arm64/; s/x86_64/amd64/')"
export GOOS=linux GOARCH="${ARCH}" CGO_ENABLED=0
mkdir "${WORK}/e2e"
(cd "${ROOT}/services/core" && go build -o "${WORK}/e2e/core" ./cmd/core) &
(cd "${ROOT}/services/agent" && go build -o "${WORK}/e2e/compute-hub-agent" ./cmd/agent) &
wait
for v in one two broken; do
  go build -ldflags "-s -w -X main.version=${v}" -o "${WORK}/e2e/program-${v}" "${HERE}/program.go"
done
cp "${HERE}/prepare.sh" "${HERE}/scenario.py" "${WORK}/e2e/"

limactl shell --workdir=/ "${VM}" -- bash -c 'rm -rf ~/e2e'
tar -C "${WORK}" --no-xattrs -cf - e2e 2>/dev/null | limactl shell --workdir=/ "${VM}" -- bash -c 'tar -C ~ -xf -'
limactl shell --workdir=/ "${VM}" -- bash -c 'cd ~/e2e && sudo bash prepare.sh "$(id -un)" && XDG_RUNTIME_DIR=/run/user/$(id -u) python3 -I scenario.py '"${1:-}"
