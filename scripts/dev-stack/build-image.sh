#!/usr/bin/env bash
# Builds the dev stage's Meerkat image (meerkat-crm-dev:latest) from the working tree
# with the production Dockerfile, so the dev stage runs what ships.
#
# Behind a TLS-intercepting proxy (Claude Code cloud sessions, many corporate
# networks) a build step cannot reach a package registry, because the containers
# trust neither the proxy nor its CA. Set DEV_BUILD_CA to the proxy's CA bundle (in a
# Claude cloud session it is found automatically) and this script builds a copy of
# the Dockerfile that trusts it in every stage and routes through the proxy.
# The Dockerfile in the repository is never changed, and without a CA this is a
# plain `docker build`.
set -euo pipefail
cd "$(dirname "$0")/../.."

TAG=${DEV_IMAGE:-meerkat-crm-dev:latest}
CA=${DEV_BUILD_CA:-}
[ -z "$CA" ] && [ -f /root/.ccr/ca-bundle.crt ] && CA=/root/.ccr/ca-bundle.crt

if [ -z "$CA" ]; then
  exec docker build -t "$TAG" .
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cp "$CA" "$work/extra-ca.crt"
# After every FROM: trust the CA for this stage (apk, Go, Node and curl read the
# system bundle or the variables set here).
awk '
  { print }
  /^FROM / {
    print "COPY --from=dev-build-ca extra-ca.crt /usr/local/share/ca-certificates/dev-build-ca.crt"
    print "RUN cat /usr/local/share/ca-certificates/dev-build-ca.crt >> /etc/ssl/certs/ca-certificates.crt"
    print "ENV SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt NODE_EXTRA_CA_CERTS=/usr/local/share/ca-certificates/dev-build-ca.crt"
  }
' Dockerfile > "$work/Dockerfile"

proxy=${HTTPS_PROXY:-${https_proxy:-}}
args=()
if [ -n "$proxy" ]; then
  # The proxy listens on the host's loopback, so the build shares the host network
  args+=(--network host --build-arg "HTTPS_PROXY=$proxy" --build-arg "https_proxy=$proxy"
         --build-arg "NO_PROXY=localhost,127.0.0.1" --build-arg "no_proxy=localhost,127.0.0.1")
fi
echo "Building $TAG trusting $CA${proxy:+ via $proxy}"
docker build -t "$TAG" -f "$work/Dockerfile" --build-context "dev-build-ca=$work" "${args[@]}" .
