#!/usr/bin/env bash
# Smoke-tests the Helm chart with a punkd image: installs both, with the bundled
# PostgreSQL, in a throwaway kind cluster, stores a fact, and checks that it
# survives a database restart, that an upgrade replaces the API key, and that
# punkd stays off the network if its key is blank.
#
# Usage: scripts/helm-smoke-test.sh <image>:<tag>
set -euo pipefail

image="${1:?usage: $0 <image>:<tag>}"
chart="$(dirname "$0")/../charts/punk-records"
cluster="punk-smoke-$$"
workdir="$(mktemp -d)"
# Leaves the caller's own kubeconfig, and the cluster it points at, alone.
export KUBECONFIG="$workdir/kubeconfig"
forward=""

cleanup() {
  local status=$?
  if [ "$status" -ne 0 ]; then
    kubectl get pods,events 2>/dev/null || true
    kubectl logs --all-containers --prefix -l app.kubernetes.io/instance=punk-records 2>/dev/null || true
  fi
  [ -z "$forward" ] || kill "$forward" 2>/dev/null || true
  kind delete cluster --name "$cluster" >/dev/null 2>&1 || true
  rm -rf "$workdir"
}
trap cleanup EXIT

kind create cluster --name "$cluster" --wait 2m
kind load docker-image "$image" --name "$cluster"

deploy() {
  helm upgrade --install punk-records "$chart" -f "$chart/ci/bundled-values.yaml" \
    --set image.repository="${image%:*}" --set image.tag="${image##*:}" --wait --timeout 5m "$@"
}

# Forwards a free local port to punkd and sets base to its address. A forward
# stays with one pod, so call it again after that pod is replaced.
connect() {
  if [ -n "$forward" ]; then
    kill "$forward" 2>/dev/null || true
    wait "$forward" 2>/dev/null || true
  fi
  # Emptied first, so that the loop below can't read the previous address.
  : >"$workdir/forward"
  kubectl port-forward svc/punk-records :8080 >"$workdir/forward" &
  forward=$!
  for _ in $(seq 30); do
    base="$(sed -n 's/^Forwarding from \(127[^ ]*\) .*/http:\/\/\1/p' "$workdir/forward")"
    [ -z "$base" ] || return 0
    sleep 1
  done
  echo "port-forward did not start" >&2
  return 1
}

key=ci-api-key
post() {
  curl -fsS -X POST "$base/api/v1/$1" -H "Authorization: Bearer $key" -H 'Content-Type: application/json' -d "$2"
}
expect_fact() {
  local results
  results="$(post facts/search '{"context":{"company":"acme","team":"checkout"},"query":"checkout pgxpool size"}')"
  grep -q 'pgxpool of 20' <<<"$results" || { echo "search did not return the stored fact: $results" >&2; exit 1; }
}

# The API server checks the parts of the chart that this test doesn't install.
helm template external "$chart" -f "$chart/ci/external-values.yaml" | kubectl apply --dry-run=server -f -

deploy
helm test punk-records

connect
post companies '{"slug":"acme","name":"Acme"}' >/dev/null
post companies/acme/units '{"slug":"payments","name":"Payments"}' >/dev/null
post companies/acme/teams '{"unit_slug":"payments","slug":"checkout","name":"Checkout"}' >/dev/null
post facts '{"context":{"company":"acme","team":"checkout"},"content":"Checkout pods use a pgxpool of 20 connections"}' >/dev/null
expect_fact

kubectl delete pod punk-records-postgresql-0
kubectl rollout status statefulset/punk-records-postgresql --timeout 2m
kubectl wait --for=condition=Available deployment/punk-records --timeout 2m

deploy --set auth.apiKey=rotated-api-key
connect
status="$(curl -sS -o /dev/null -w '%{http_code}' "$base/api/v1/companies" -H "Authorization: Bearer $key")"
[ "$status" = 401 ] || { echo "the old API key got $status, want 401" >&2; exit 1; }
key=rotated-api-key
expect_fact

# The longest release name helm allows. Kubernetes adds to the names of StatefulSet pods.
longest="$(printf 'n%.0s' $(seq 53))"
helm install "$longest" "$chart" -f "$chart/ci/bundled-values.yaml" \
  --set image.repository="${image%:*}" --set image.tag="${image##*:}" --wait --timeout 2m >/dev/null
helm uninstall "$longest"

# A Secret can hold a blank key, which the chart can't see. punkd must then stay off the network.
kubectl create secret generic blank --from-literal=api-key=
if deploy --set auth.existingSecret.name=blank --timeout 30s; then
  echo "a blank API key was accepted" >&2
  exit 1
fi
logs="$(kubectl logs -l app.kubernetes.io/component=punkd --tail=-1)"
grep -qF '"addr":"127.0.0.1:8080"' <<<"$logs" || { echo "punkd with a blank key is not on loopback: $logs" >&2; exit 1; }

echo "chart smoke test passed: $image"
