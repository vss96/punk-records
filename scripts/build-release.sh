#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${REPO_ROOT}"

VERSION="${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"
COMMIT="${COMMIT:-$(git rev-parse --short=12 HEAD 2>/dev/null || echo "")}"
COMMIT="${COMMIT:0:12}"
DATE="${DATE:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}"
OUT_DIR="${OUT_DIR:-dist}"
TARGETS="${TARGETS:-linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64}"

case "${OUT_DIR}" in
  ""|"/"|"."|"..")
    echo "Refusing unsafe OUT_DIR=${OUT_DIR}" >&2
    exit 1
    ;;
esac

LDFLAGS="-s -w -X github.com/vss96/punk-records/internal/version.Version=${VERSION}"
if [[ -n "${COMMIT}" ]]; then
  LDFLAGS="${LDFLAGS} -X github.com/vss96/punk-records/internal/version.Commit=${COMMIT}"
fi
if [[ -n "${DATE}" ]]; then
  LDFLAGS="${LDFLAGS} -X github.com/vss96/punk-records/internal/version.Date=${DATE}"
fi

rm -rf "${OUT_DIR}"
mkdir -p "${OUT_DIR}"

read -ra target_list <<< "${TARGETS}"
for target in "${target_list[@]}"; do
  goos="${target%/*}"
  goarch="${target#*/}"
  ext=""
  if [[ "${goos}" == "windows" ]]; then
    ext=".exe"
  fi

  stage_name="punk-records_${VERSION}_${goos}_${goarch}"
  stage_dir="${OUT_DIR}/${stage_name}"
  mkdir -p "${stage_dir}"

  echo "Building ${goos}/${goarch} (${VERSION})..."
  for bin in punkd punk-mcp punk; do
    CGO_ENABLED=0 GOOS="${goos}" GOARCH="${goarch}" \
      go build -trimpath -ldflags "${LDFLAGS}" \
      -o "${stage_dir}/${bin}${ext}" "./cmd/${bin}"
  done

  cp LICENSE README.md "${stage_dir}/"

  if [[ "${goos}" == "windows" ]]; then
    (
      cd "${OUT_DIR}"
      if command -v zip >/dev/null 2>&1; then
        zip -q -r "${stage_name}.zip" "${stage_name}"
      else
        python3 -c '
import os, sys, zipfile
root = sys.argv[1]
with zipfile.ZipFile(root + ".zip", "w", zipfile.ZIP_DEFLATED) as zf:
    for dirpath, _, filenames in os.walk(root):
        for fn in sorted(filenames):
            p = os.path.join(dirpath, fn)
            zf.write(p, p)
' "${stage_name}"
      fi
    )
  else
    tar -C "${OUT_DIR}" -czf "${OUT_DIR}/${stage_name}.tar.gz" "${stage_name}"
  fi

  rm -rf "${stage_dir}"
done

(
  cd "${OUT_DIR}"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum punk-records_* > checksums.txt
  else
    shasum -a 256 punk-records_* > checksums.txt
  fi
)

echo "Release artifacts written to ${OUT_DIR}/:"
ls -lh "${OUT_DIR}/"
