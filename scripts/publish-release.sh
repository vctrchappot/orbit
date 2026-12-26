#!/usr/bin/env bash
# Signs the draft release that CI built for a tag and publishes it. Run this on
# the machine that holds the release key; the key is never uploaded.
set -euo pipefail

TAG="${1:?usage: publish-release.sh vX.Y.Z}"
KEY="${RELEASE_KEY:-${HOME}/.config/compute-hub/release.key}"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
[[ -f "${KEY}" ]] || { echo "error: no release key at ${KEY}" >&2; exit 1; }

WORK="$(mktemp -d)"
gh release download "${TAG}" --dir "${WORK}"
# The signature is what every device trusts, so CI's word is not enough.
"${ROOT}/scripts/verify-release.sh" "${TAG}" "${WORK}"
(cd "${ROOT}/services/agent" && go run ./cmd/release seal --key "${KEY}" \
  --bundle "${WORK}/orbit-server-linux-amd64.unsigned.tar.gz" --out "${WORK}/signed")
gh release upload "${TAG}" "${WORK}/signed/orbit-server-linux-amd64.tar.gz" "${WORK}/signed/orbit-server-linux-amd64.release.json" --clobber
gh release edit "${TAG}" --draft=false
echo "Published ${TAG}. Downloaded files are in ${WORK}."
