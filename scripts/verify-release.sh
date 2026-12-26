#!/usr/bin/env bash
# Builds the programs of a release again on this machine, from the tag, and
# compares them with the files that CI made. The same source gives the same
# bytes, so a difference means that somebody changed them on the way.
#
#   verify-release.sh vX.Y.Z <folder with the downloaded release files>
#
# The web app is not compared: Next.js does not build the same bytes twice.
set -euo pipefail

TAG="${1:?usage: verify-release.sh vX.Y.Z <folder>}"
FILES="$(cd "${2:?usage: verify-release.sh vX.Y.Z <folder>}" && pwd)"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
[[ "${TAG}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "error: ${TAG} is not a release tag" >&2; exit 1; }

WORK="$(mktemp -d)"
trap 'chmod -R u+w "${WORK}" && rm -rf "${WORK}"' EXIT
SRC="${WORK}/src"
git clone --quiet --no-local --branch "${TAG}" -c advice.detachedHead=false "${ROOT}" "${SRC}"
[[ "v$(cat "${SRC}/VERSION")" == "${TAG}" ]] || { echo "error: the tag does not match the VERSION file" >&2; exit 1; }

echo "Building ${TAG} ($(git -C "${SRC}" rev-parse --short HEAD)) again …"
make -C "${SRC}" build-agent-all dist-cli >/dev/null
# As in the Makefile, for the one platform of the server.
(cd "${SRC}/services/core" && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath \
  -ldflags "-s -w -X github.com/vctr/compute-hub/services/core/internal/config.Version=${TAG#v}" -o "${SRC}/bin/compute-hub-core" ./cmd/core)

checked=0 bad=0
same() { # built file, file of the release
  checked=$((checked + 1))
  if ! cmp -s "$1" "$2"; then
    echo "DIFFERENT: ${2#"${WORK}"/}" >&2
    bad=$((bad + 1))
  fi
}

# A draft has the unsigned bundle, a published release the signed one as well.
for bundle in "${FILES}"/orbit-server-linux-amd64*.tar.gz; do
  GOT="${WORK}/$(basename "${bundle}" .tar.gz)"
  mkdir "${GOT}"
  tar -xzf "${bundle}" --strip-components 1 -C "${GOT}"
  same "${SRC}/bin/compute-hub-core" "${GOT}/compute-hub-core"
  for f in deploy/server/install.sh deploy/server/gateway.mjs VERSION; do same "${SRC}/${f}" "${GOT}/$(basename "${f}")"; done
  for platform in darwin-arm64 linux-amd64 linux-arm64 windows-amd64; do
    for f in "${SRC}/bin/${platform}"/compute-hub-agent*; do same "${f}" "${GOT}/releases/${platform}/$(basename "${f}")"; done
    for f in "${SRC}/bin/${platform}"/orbit-helper*; do same "${f}" "${GOT}/releases/helper/${platform}/$(basename "${f}")"; done
  done
  # Nothing else may be in there, apart from the web app and the signed lists.
  extra="$(cd "${GOT}" && find . -type f ! -path './web/*' | grep -vxE '\./(compute-hub-core|install\.sh|gateway\.mjs|VERSION|update\.pub|releases/(helper/)?manifest\.(json|sig)|releases/(darwin-arm64|linux-amd64|linux-arm64|windows-amd64)/compute-hub-agentw?(\.exe)?|releases/helper/(darwin-arm64|linux-amd64|linux-arm64|windows-amd64)/orbit-helper(\.exe)?)' || true)"
  if [[ -n "${extra}" ]]; then
    echo "UNEXPECTED in $(basename "${bundle}"): ${extra}" >&2
    bad=$((bad + 1))
  fi
done
for f in "${SRC}"/bin/dist/orbit-cli-*; do same "${f}" "${FILES}/$(basename "${f}")"; done
for arch in amd64 arm64; do
  mkdir "${WORK}/linux-${arch}"
  tar -xzf "${FILES}/compute-hub-agent-linux-${arch}.tar.gz" -C "${WORK}/linux-${arch}"
  same "${SRC}/bin/linux-${arch}/compute-hub-agent" "${WORK}/linux-${arch}/compute-hub-agent"
  same "${SRC}/scripts/install-agent-linux.sh" "${WORK}/linux-${arch}/install-agent-linux.sh"
done
unzip -q "${FILES}/compute-hub-agent-windows-amd64.zip" -d "${WORK}/windows"
for f in "${SRC}"/bin/windows-amd64/compute-hub-agent*.exe; do same "${f}" "${WORK}/windows/$(basename "${f}")"; done
same "${SRC}/scripts/install-agent-windows.ps1" "${WORK}/windows/install-agent-windows.ps1"

if [[ ${bad} -gt 0 ]]; then
  echo "error: ${bad} of ${checked} files are not what this source gives. Do not sign or install them." >&2
  exit 1
fi
echo "All ${checked} programs and scripts match the source of ${TAG}."
