#!/usr/bin/env bash
# Lints and renders the Helm chart with each set of values in its ci/ directory,
# and checks that it refuses values punkd could not run with.
#
# Usage: scripts/helm-lint.sh
set -euo pipefail

chart="$(dirname "$0")/../charts/punk-records"
# Rendering checks the chart's kubeVersion against this, not against a cluster.
render() { helm template punk-records "$chart" --kube-version 1.30.0 "$@"; }

for values in "$chart"/ci/*-values.yaml; do
  helm lint --strict "$chart" -f "$values"
  render -f "$values" >/dev/null
done

# refuses <expected message> <helm arguments>...
refuses() {
  local want="$1" output
  shift
  if output="$(render "$@" 2>&1)"; then
    echo "rendered, but should have failed with \"$want\": $*" >&2
    exit 1
  fi
  grep -qF -- "$want" <<<"$output" || { echo "want \"$want\" for $*, got: $output" >&2; exit 1; }
}
bundled=(-f "$chart/ci/bundled-values.yaml")
external=(-f "$chart/ci/external-values.yaml")
gateway=(-f "$chart/ci/gateway-values.yaml")
refuses 'Set auth.apiKey' "${bundled[@]}" --set auth.apiKey=
refuses 'Set auth.apiKey' "${bundled[@]}" --set-string 'auth.apiKey=   '
refuses 'Set database.url' "${bundled[@]}" --set postgresql.enabled=false
refuses 'Set postgresql.password' "${bundled[@]}" --set postgresql.password=
refuses 'not both' "${external[@]}" --set postgresql.enabled=true
refuses 'Set embedding.provider' "${bundled[@]}" --set embedding.provider=
refuses 'Set embedding.apiKey' "${external[@]}" --set embedding.existingSecret.name=
refuses 'Set embedding.baseURL' "${gateway[@]}" --set embedding.baseURL=
refuses 'Set httpRoute.parentRefs' "${gateway[@]}" --set-json 'httpRoute.parentRefs=[]'
refuses 'Set ingress.host' "${external[@]}" --set ingress.host=
refuses 'apikey' "${bundled[@]}" --set auth.apikey=misspelled
refuses "extraEnv can't set PUNK_API_KEY" "${bundled[@]}" --set 'extraEnv[0].name=PUNK_API_KEY,extraEnv[0].value=x'
refuses "podLabels can't set app.kubernetes.io/component" "${bundled[@]}" --set-string 'podLabels.app\.kubernetes\.io/component=x'

# A label can't hold a digest, but the image has to.
pinned="$(render "${bundled[@]}" --set image.tag=1.2.3@sha256:abc)"
grep -qF 'image: ghcr.io/vss96/punk-records:1.2.3@sha256:abc' <<<"$pinned"
grep -qF 'app.kubernetes.io/version: "1.2.3"' <<<"$pinned"

# Names that YAML would read as numbers or booleans stay strings.
numeric="$(render "${external[@]}" --set-string 'fullnameOverride=123,auth.existingSecret.name=456,ingress.className=true,ingress.tlsSecretName=789')"
if grep -nE '(name|Name|key): (123|456|true|789)$' <<<"$numeric"; then
  echo "the names above are not quoted" >&2
  exit 1
fi

echo "chart checks passed"
