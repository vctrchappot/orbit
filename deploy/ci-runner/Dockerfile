# Optional runner image with the tools the official one lacks: gcc, make,
# the GitHub CLI and, on x64, Google Chrome for browser tests.
# Build it on every device that should use it, and rebuild it monthly: GitHub
# stops accepting old runner versions.
#
#   podman build --pull -t localhost/orbit-runner -f deploy/ci-runner/Dockerfile deploy/ci-runner
#   compute-hub-agent configure --ci-image localhost/orbit-runner
FROM ghcr.io/actions/actions-runner:latest
USER root
RUN apt-get update \
 && apt-get install -y --no-install-recommends build-essential ca-certificates curl git python3 unzip xz-utils zip \
 && curl -fsSL https://cli.github.com/packages/githubcli-archive-keyring.gpg -o /usr/share/keyrings/githubcli.gpg \
 && chmod a+r /usr/share/keyrings/githubcli.gpg \
 && echo "deb [arch=$(dpkg --print-architecture) signed-by=/usr/share/keyrings/githubcli.gpg] https://cli.github.com/packages stable main" > /etc/apt/sources.list.d/github-cli.list \
 && apt-get update \
 && apt-get install -y --no-install-recommends gh \
 && if [ "$(dpkg --print-architecture)" = amd64 ]; then \
      curl -fsSL -o /tmp/chrome.deb https://dl.google.com/linux/direct/google-chrome-stable_current_amd64.deb \
      && apt-get install -y --no-install-recommends /tmp/chrome.deb fonts-liberation fonts-noto-color-emoji \
      && rm /tmp/chrome.deb; \
    fi \
 && apt-get clean
USER runner
