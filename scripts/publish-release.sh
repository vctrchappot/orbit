#!/usr/bin/env bash
# Signs the draft release that CI built for a tag and publishes it. Run this on
# the machine that holds the release key; the key is never uploaded. On a Mac it
# first tests the tagged agent there, because CI only covers Linux.
set -euo pipefail

TAG="${1:?usage: publish-release.sh vX.Y.Z}"
KEY="${RELEASE_KEY:-${HOME}/.config/compute-hub/release.key}"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
[[ -f "${KEY}" ]] || { echo "error: no release key at ${KEY}" >&2; exit 1; }

WORK="$(mktemp -d)"
if [[ "$(uname -s)" == "Darwin" ]]; then
  git -C "${ROOT}" fetch -q origin tag "${TAG}" --no-tags
  git -C "${ROOT}" worktree add -q --detach "${WORK}/src" "${TAG}"
  trap 'git -C "${ROOT}" worktree remove --force "${WORK}/src"' EXIT
  echo "Testing ${TAG} on macOS before signing..."
  (cd "${WORK}/src/services/agent" && go vet ./... && go test ./...)
  (cd "${WORK}/src" && python3 scripts/e2e.py)
fi
gh release download "${TAG}" --pattern 'orbit-server-linux-amd64.unsigned.tar.gz' --dir "${WORK}"
(cd "${ROOT}/services/agent" && go run ./cmd/release seal --key "${KEY}" \
  --bundle "${WORK}/orbit-server-linux-amd64.unsigned.tar.gz" --out "${WORK}/signed")
gh release upload "${TAG}" "${WORK}/signed/orbit-server-linux-amd64.tar.gz" "${WORK}/signed/orbit-server-linux-amd64.release.json" --clobber
gh release edit "${TAG}" --draft=false
echo "Published ${TAG}. Downloaded files are in ${WORK}."
