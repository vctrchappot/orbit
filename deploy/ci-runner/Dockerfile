# Optional runner image with the build tools the official one lacks (gcc, make).
# Build it on every device that should use it, and rebuild it monthly: GitHub
# stops accepting old runner versions.
#
#   podman build --pull -t localhost/orbit-runner -f deploy/ci-runner/Dockerfile deploy/ci-runner
#   compute-hub-agent configure --ci-image localhost/orbit-runner
FROM ghcr.io/actions/actions-runner:latest
USER root
RUN apt-get update \
 && apt-get install -y --no-install-recommends build-essential ca-certificates curl git python3 unzip xz-utils zip \
 && apt-get clean
USER runner
