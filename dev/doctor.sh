#!/bin/sh
# Checks that this machine can run the dev stage.
cd "$(dirname "$0")" || exit 1
# Read the ports from .env without running the file as shell code.
for name in MEERKAT_PORT BAIKAL_PORT MAILPIT_PORT; do
    value=$(sed -n "s/^$name=\([0-9]*\).*/\1/p" .env 2>/dev/null | tail -1)
    [ -n "$value" ] && eval "$name=$value"
done
fail=0
ok() { echo "ok    $1"; }
bad() { echo "FAIL  $1"; fail=1; }

docker info >/dev/null 2>&1 && ok "Docker is running" || bad "Docker is not running"

version=$(docker compose version --short 2>/dev/null | sed 's/^v//')
case "$version" in
    "") bad "docker compose v2 is missing" ;;
    1.*|2.[0-9].*|2.1[0-6].*) bad "docker compose $version is older than 2.17" ;;
    *) ok "docker compose $version" ;;
esac

free=$(df -Pk . | awk 'NR==2 {print int($4 / 1048576)}')
[ "$free" -ge 10 ] && ok "${free} GB free" || bad "only ${free} GB free, need 10"

running=$(docker compose -f compose.yml ps -q 2>/dev/null)
for port in "${MEERKAT_PORT:-7400}" "${BAIKAL_PORT:-8800}" "${MAILPIT_PORT:-8825}"; do
    if [ -z "$running" ] && command -v nc >/dev/null && nc -z 127.0.0.1 "$port" 2>/dev/null; then
        bad "port $port is in use (change it in dev/.env)"
    else
        ok "port $port"
    fi
done
exit $fail
