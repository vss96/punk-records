#!/usr/bin/env bash
# Smoke-tests a punkd image: starts it on the in-memory store, seeds an org,
# stores and searches a fact over REST, and checks that the container runs as
# the non-root user and that its HEALTHCHECK reports healthy.
#
# Usage: scripts/docker-smoke-test.sh <image>
set -euo pipefail

image="${1:?usage: $0 <image>}"
name="punkd-smoke-$$"

# Set before `docker run`, so a container that is created but fails to start is removed too.
cleanup() {
  local status=$?
  if [ "$status" -ne 0 ]; then docker logs "$name" 2>/dev/null || true; fi
  docker rm -f "$name" >/dev/null 2>&1 || true
}
trap cleanup EXIT

# Publish on a free loopback port so a punkd already running on 8080 is no obstacle.
docker run -d --name "$name" -p 127.0.0.1::8080 "$image" >/dev/null
base="http://$(docker port "$name" 8080/tcp | head -n1)"

ready=""
for _ in $(seq 30); do
  if curl -fsS "$base/readyz" >/dev/null 2>&1; then ready=yes; break; fi
  sleep 1
done
[ -n "$ready" ] || { echo "punkd did not become ready" >&2; exit 1; }

post() { curl -fsS -X POST "$base/api/v1/$1" -H 'Content-Type: application/json' -d "$2"; }
post companies '{"slug":"acme","name":"Acme"}' >/dev/null
post companies/acme/units '{"slug":"payments","name":"Payments"}' >/dev/null
post companies/acme/teams '{"unit_slug":"payments","slug":"checkout","name":"Checkout"}' >/dev/null
post facts '{"context":{"company":"acme","team":"checkout"},"content":"Checkout pods use a pgxpool of 20 connections"}' >/dev/null
results="$(post facts/search '{"context":{"company":"acme","team":"checkout"},"query":"checkout pgxpool size"}')"
grep -q 'pgxpool of 20' <<<"$results" || { echo "search did not return the stored fact: $results" >&2; exit 1; }

user="$(docker exec "$name" id -un)"
[ "$user" = punk ] || { echo "container runs as $user, want punk" >&2; exit 1; }

health=""
for _ in $(seq 30); do
  health="$(docker inspect -f '{{.State.Health.Status}}' "$name")"
  [ "$health" = healthy ] && break
  sleep 1
done
[ "$health" = healthy ] || { echo "HEALTHCHECK status is $health, want healthy" >&2; exit 1; }

echo "smoke test passed: $image"
