#!/usr/bin/env bash
set -euo pipefail

# Build standalone WeMemo Pi Agent sidecar using Bun (`bun build --compile`)
# and stage into resources/<goos>-<goarch>/wememo-agent[.exe] (or custom target).
#
# Usage:
#   ./scripts/build-agent.sh                     # build for current host platform
#   ./scripts/build-agent.sh darwin/arm64        # build for specified platform(s)

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
APP_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
AGENT_DIR="${APP_DIR}/tools/wememo-agent"

host_os="$(go env GOOS)"
host_arch="$(go env GOARCH)"
PLATFORMS="${1:-${host_os}/${host_arch}}"

if [[ ! -d "${AGENT_DIR}/node_modules/@earendil-works/pi-ai" ]] || [[ ! -d "${AGENT_DIR}/node_modules/@earendil-works/pi-mcp" ]]; then
  echo "📦 Installing wememo-agent Pi SDK dependencies..."
  (cd "${AGENT_DIR}" && bun install --frozen-lockfile)
fi

build_one() {
  local plat="$1"
  local bun_target=""
  local pdir="${plat/\//-}"
  local bin_name="wememo-agent"
  case "${plat}" in
    darwin/arm64)  bun_target="bun-darwin-arm64" ;;
    darwin/amd64)  bun_target="bun-darwin-x64" ;;
    windows/amd64) bun_target="bun-windows-x64"; bin_name="wememo-agent.exe" ;;
    windows/arm64) bun_target="bun-windows-x64"; bin_name="wememo-agent.exe" ;;
    linux/amd64)   bun_target="bun-linux-x64" ;;
    linux/arm64)   bun_target="bun-linux-arm64" ;;
    *)
      echo "❌ Unsupported platform: ${plat}" >&2
      return 1
      ;;
  esac
  local out_dir="${APP_DIR}/resources/${pdir}"
  mkdir -p "${out_dir}"
  echo "🔨 Compiling wememo-agent (${bun_target}) -> resources/${pdir}/${bin_name}"
  (
    cd "${AGENT_DIR}"
    bun build --compile --minify --target="${bun_target}" src/server.ts --outfile "${out_dir}/${bin_name}"
  )
  ls -lh "${out_dir}/${bin_name}"
}

IFS=',' read -r -a _plats <<< "${PLATFORMS}"
for plat in "${_plats[@]}"; do
  build_one "${plat}"
done
