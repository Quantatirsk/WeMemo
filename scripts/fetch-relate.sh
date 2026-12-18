#!/usr/bin/env bash
set -euo pipefail

# Stage official RelateDB v1.7.0 CLI binaries into wememo/resources/<goos>-<goarch>/relate[.exe]
# with SHA-256 verification so MyGo bundles and signs them cleanly across all 6 desktop targets.
#
# Usage:
#   ./scripts/fetch-relate.sh [version] [platforms_csv]   # default: v1.7.0, all 6 platforms
#   RELATE_LOCAL_BIN=/path/to/relate ./scripts/fetch-relate.sh

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
APP_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
RES_DIR="${APP_DIR}/resources"
VERSION="${1:-v1.7.0}"
PLATFORMS_CSV="${2:-darwin/arm64,darwin/amd64,linux/arm64,linux/amd64,windows/amd64,windows/arm64}"
REPO="relatedb/relate"

if [[ -n "${RELATE_LOCAL_BIN:-}" ]]; then
  HOST_OS="$(go env GOOS)"
  HOST_ARCH="$(go env GOARCH)"
  BIN_NAME="relate"
  [[ "${HOST_OS}" == "windows" ]] && BIN_NAME="relate.exe"
  DEST="${RES_DIR}/${HOST_OS}-${HOST_ARCH}/${BIN_NAME}"
  mkdir -p "$(dirname "${DEST}")"
  cp "${RELATE_LOCAL_BIN}" "${DEST}"
  chmod +x "${DEST}"
  echo "✅ Staged local relate binary -> ${DEST}"
  exit 0
fi

BASE_URL="https://github.com/${REPO}/releases/latest/download"
if [[ "${VERSION}" != "latest" ]]; then
  BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
fi

# Pinned official SHA-256 digests for RelateDB v1.7.0 release binaries.
expected_sha256_v170() {
  case "$1" in
    relate-darwin-arm64)      echo "6b2b679be2b312a7fa4dfc46235c16465b40defa73092891baffd0e6e921f378" ;;
    relate-darwin-amd64)      echo "fa01412d6524acc169e27fb84218f34cb5949743160132ba0377b6453f7d93e9" ;;
    relate-linux-arm64)       echo "92b8f4236cc878a214eee591e9c483e9b78ca74d15d32ebbe9e27c11af8c7024" ;;
    relate-linux-amd64)       echo "9568b11f59f7755b77d0d4cb631d221cddedec65c47a3e3d287fa5d2dd5ca1e1" ;;
    relate-windows-amd64.exe) echo "a40512a473d43cd35ca2cc39ee54ab28f95a3a7037e2be53c1b9dd6875bfd7f1" ;;
    *)                        echo "" ;;
  esac
}

verify_sha256() {
  local file="$1"
  local want="$2"
  [[ -z "${want}" ]] && return 0
  local got
  if command -v sha256sum >/dev/null 2>&1; then
    got="$(sha256sum "${file}" | awk '{print $1}')"
  else
    got="$(shasum -a 256 "${file}" | awk '{print $1}')"
  fi
  if [[ "${got}" != "${want}" ]]; then
    echo "❌ SHA-256 mismatch for ${file}: got ${got}, want ${want}" >&2
    rm -f "${file}"
    exit 1
  fi
}

stage_one() {
  local plat="$1"
  local asset="$2"
  local out_name="$3"
  local dest="${RES_DIR}/${plat}/${out_name}"
  local want_sha=""
  if [[ "${VERSION}" == "v1.7.0" ]]; then
    want_sha="$(expected_sha256_v170 "${asset}")"
  fi
  mkdir -p "$(dirname "${dest}")"
  echo "Downloading ${asset} (${VERSION}) -> ${dest}"
  curl -fL --retry 3 --retry-delay 2 "${BASE_URL}/${asset}" -o "${dest}.tmp"
  verify_sha256 "${dest}.tmp" "${want_sha}"
  mv "${dest}.tmp" "${dest}"
  chmod +x "${dest}"
}

IFS=',' read -r -a TARGETS <<< "${PLATFORMS_CSV}"
for plat in "${TARGETS[@]}"; do
  case "${plat}" in
    darwin/arm64)  stage_one "darwin-arm64"  "relate-darwin-arm64"      "relate" ;;
    darwin/amd64)  stage_one "darwin-amd64"  "relate-darwin-amd64"      "relate" ;;
    linux/arm64)   stage_one "linux-arm64"   "relate-linux-arm64"       "relate" ;;
    linux/amd64)   stage_one "linux-amd64"   "relate-linux-amd64"       "relate" ;;
    windows/amd64) stage_one "windows-amd64" "relate-windows-amd64.exe" "relate.exe" ;;
    windows/arm64)
      if [[ ! -f "${RES_DIR}/windows-amd64/relate.exe" ]]; then
        stage_one "windows-amd64" "relate-windows-amd64.exe" "relate.exe"
      fi
      mkdir -p "${RES_DIR}/windows-arm64"
      cp "${RES_DIR}/windows-amd64/relate.exe" "${RES_DIR}/windows-arm64/relate.exe"
      ;;
    *) echo "⚠️  Unsupported relate target: ${plat}" >&2 ;;
  esac
done

echo "✅ RelateDB (${VERSION}) binaries staged under ${RES_DIR}/<goos>-<goarch>/"
