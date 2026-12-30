#!/usr/bin/env bash
# Runs as root in the throwaway machine. Can run again.
set -euo pipefail
USER_NAME="$1"
export DEBIAN_FRONTEND=noninteractive

if ! command -v podman >/dev/null || ! command -v htpasswd >/dev/null; then
  apt-get update -qq
  apt-get install -y -qq podman uidmap passt jq apache2-utils openssl curl python3 >/dev/null
fi
command -v tailscale >/dev/null || curl -fsSL https://tailscale.com/install.sh | sh >/dev/null
if ! command -v headscale >/dev/null; then
  v="$(curl -fsSL https://api.github.com/repos/juanfont/headscale/releases/latest | jq -r .tag_name | tr -d v)"
  curl -fsSLo /tmp/headscale.deb "https://github.com/juanfont/headscale/releases/download/v${v}/headscale_${v}_linux_$(dpkg --print-architecture).deb"
  apt-get install -y -qq /tmp/headscale.deb >/dev/null
fi
loginctl enable-linger "${USER_NAME}"

# The second device is a network namespace behind its own cable.
if ! ip netns list | grep -q '^player'; then
  ip netns add player
  ip link add cable0 type veth peer name cable1 netns player
  ip addr add 198.51.100.1/24 dev cable0
  ip link set cable0 up
  ip -n player addr add 198.51.100.2/24 dev cable1
  ip -n player link set cable1 up
  ip -n player link set lo up
  ip -n player route add default via 198.51.100.1
fi

# The registry has an address that is not one of a home network: containers and the
# workload account rightly do not get there.
ip link show registry0 >/dev/null 2>&1 || { ip link add registry0 type dummy; ip addr add 203.0.113.10/32 dev registry0; ip link set registry0 up; }
grep -q registry.orbit-e2e.net /etc/hosts || echo "203.0.113.10 registry.orbit-e2e.net" >> /etc/hosts

sed -i 's|^server_url:.*|server_url: http://198.51.100.1:8090|; s|^listen_addr:.*|listen_addr: 0.0.0.0:8090|; s|^  base_domain:.*|  base_domain: tail.orbit-e2e.net|; s|^  override_local_dns:.*|  override_local_dns: false|' /etc/headscale/config.yaml
systemctl enable headscale >/dev/null 2>&1
systemctl restart headscale
for _ in $(seq 30); do headscale users list >/dev/null 2>&1 && break; sleep 0.5; done
headscale users list -o json | jq -e '.[]? | select(.name=="e2e")' >/dev/null || headscale users create e2e >/dev/null
ID="$(headscale users list -o json | jq -r '.[] | select(.name=="e2e") | .id')"
key() { headscale preauthkeys create --user "${ID}" --expiration 1h -o json | jq -r .key; }

systemctl enable --now tailscaled >/dev/null 2>&1
tailscale status >/dev/null 2>&1 || tailscale up --login-server http://198.51.100.1:8090 --authkey "$(key)" --hostname server --accept-dns=false
tailscale set --operator="${USER_NAME}"
if ! systemctl is-active -q player-tailscaled; then
  systemd-run -q --unit player-tailscaled ip netns exec player tailscaled --statedir=/var/lib/player-tailscale --socket=/run/player-tailscale.sock --port=0
  sleep 2
fi
tailscale --socket=/run/player-tailscale.sock status >/dev/null 2>&1 ||
  tailscale --socket=/run/player-tailscale.sock up --login-server http://198.51.100.1:8090 --authkey "$(key)" --hostname player --accept-dns=false --netfilter-mode=off

# A certificate that the whole machine trusts.
CERTS=/etc/orbit-e2e
if [[ ! -e "${CERTS}/registry.crt" ]]; then
  mkdir -p "${CERTS}"
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 30 -subj "/CN=registry.orbit-e2e.net" \
    -addext "subjectAltName=DNS:registry.orbit-e2e.net" -keyout "${CERTS}/registry.key" -out "${CERTS}/registry.crt" 2>/dev/null
  htpasswd -Bbn robot registry-password-e2e > "${CERTS}/htpasswd"
  cp "${CERTS}/registry.crt" /usr/local/share/ca-certificates/orbit-e2e.crt
  update-ca-certificates >/dev/null 2>&1
fi
podman container exists registry-e2e || podman run -d --name registry-e2e --network host -v "${CERTS}:/certs:ro" \
  -e REGISTRY_HTTP_ADDR=203.0.113.10:443 -e REGISTRY_HTTP_TLS_CERTIFICATE=/certs/registry.crt -e REGISTRY_HTTP_TLS_KEY=/certs/registry.key \
  -e REGISTRY_AUTH=htpasswd -e REGISTRY_AUTH_HTPASSWD_REALM=e2e -e REGISTRY_AUTH_HTPASSWD_PATH=/certs/htpasswd docker.io/library/registry:2 >/dev/null
podman start registry-e2e >/dev/null

# The images, whose digests the scenario reads.
cd "$(dirname "$0")"
for _ in $(seq 20); do podman login -u robot -p registry-password-e2e registry.orbit-e2e.net >/dev/null 2>&1 && break; sleep 0.5; done
for v in one two broken; do
  printf 'FROM scratch\nCOPY program-%s /program\nUSER 1000\nENTRYPOINT ["/program"]\n' "${v}" > "Containerfile.${v}"
  podman build -q -f "Containerfile.${v}" -t "registry.orbit-e2e.net/team/game:${v}" . >/dev/null
  podman push -q --digestfile "digest-${v}" "registry.orbit-e2e.net/team/game:${v}"
  chmod 644 "digest-${v}"
done
podman logout registry.orbit-e2e.net >/dev/null
