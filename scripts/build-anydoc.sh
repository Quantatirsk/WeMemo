#!/usr/bin/env bash
set -euo pipefail

# Build standalone MIT wememo-anydoc CLI (anydoc 0.2.5 + built-in hayro 0.10 PDF visual renderer)
# and stage into wememo/resources/<goos>-<goarch>/wememo-anydoc[.exe] for MyGo bundling.
#
# Usage:
#   ./scripts/build-anydoc.sh                         # build host platform (plus cross targets if linkers exist)
#   ./scripts/build-anydoc.sh darwin/arm64,windows/amd64

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
APP_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
TOOL_DIR="${APP_DIR}/tools/wememo-anydoc"
if command -v rustup >/dev/null 2>&1; then
  export PATH="$(dirname "$(rustup which cargo)"):${PATH}"
fi
HOST_OS="$(go env GOOS)"
HOST_ARCH="$(go env GOARCH)"

TARGETS_CSV="${1:-${HOST_OS}/${HOST_ARCH}}"
IFS=',' read -r -a TARGETS <<< "${TARGETS_CSV}"

build_rust_target() {
  local plat_dir="$1"
  local rust_triple="$2"
  local bin_name="$3"
  local linker_env="${4:-}"
  local linker_val="${5:-}"

  echo "Building wememo-anydoc (${rust_triple}) -> resources/${plat_dir}/${bin_name}"
  (
    cd "${TOOL_DIR}"
    if [[ -n "${linker_env}" ]]; then
      env "${linker_env}=${linker_val}" cargo build --release --target "${rust_triple}"
    else
      cargo build --release --target "${rust_triple}"
    fi
  )
  local src="${TOOL_DIR}/target/${rust_triple}/release/${bin_name}"
  local dst="${APP_DIR}/resources/${plat_dir}/${bin_name}"
  mkdir -p "$(dirname "${dst}")"
  cp "${src}" "${dst}"
  chmod +x "${dst}"
  echo "✅ Staged ${dst} ($(du -sh "${dst}" | awk '{print $1}'))"
}

for plat in "${TARGETS[@]}"; do
  case "${plat}" in
    darwin/arm64)
      build_rust_target "darwin-arm64" "aarch64-apple-darwin" "wememo-anydoc"
      ;;
    darwin/amd64)
      build_rust_target "darwin-amd64" "x86_64-apple-darwin" "wememo-anydoc"
      ;;
    windows/amd64)
      if command -v x86_64-w64-mingw32-gcc >/dev/null 2>&1; then
        build_rust_target "windows-amd64" "x86_64-pc-windows-gnu" "wememo-anydoc.exe" \
          "CARGO_TARGET_X86_64_PC_WINDOWS_GNU_LINKER" "x86_64-w64-mingw32-gcc"
      else
        build_rust_target "windows-amd64" "x86_64-pc-windows-msvc" "wememo-anydoc.exe"
      fi
      ;;
    windows/arm64)
      # Reuse Windows x64 binary (runs natively via Prism on Windows 11 ARM64).
      if [[ ! -f "${APP_DIR}/resources/windows-amd64/wememo-anydoc.exe" ]]; then
        "${BASH_SOURCE[0]}" "windows/amd64"
      fi
      mkdir -p "${APP_DIR}/resources/windows-arm64"
      cp "${APP_DIR}/resources/windows-amd64/wememo-anydoc.exe" "${APP_DIR}/resources/windows-arm64/wememo-anydoc.exe"
      echo "✅ Staged ${APP_DIR}/resources/windows-arm64/wememo-anydoc.exe (x64 Prism-compatible)"
      ;;
    linux/amd64)
      RUST_LLD="$(find "$(rustc --print sysroot)" -name rust-lld -print -quit)"
      if [[ -n "${RUST_LLD}" ]]; then
        RUSTFLAGS="-C linker=${RUST_LLD} -C linker-flavor=ld.lld" build_rust_target "linux-amd64" "x86_64-unknown-linux-musl" "wememo-anydoc"
      else
        build_rust_target "linux-amd64" "x86_64-unknown-linux-gnu" "wememo-anydoc"
      fi
      ;;
    linux/arm64)
      RUST_LLD="$(find "$(rustc --print sysroot)" -name rust-lld -print -quit)"
      if [[ -n "${RUST_LLD}" ]]; then
        RUSTFLAGS="-C linker=${RUST_LLD} -C linker-flavor=ld.lld" build_rust_target "linux-arm64" "aarch64-unknown-linux-musl" "wememo-anydoc"
      else
        build_rust_target "linux-arm64" "aarch64-unknown-linux-gnu" "wememo-anydoc"
      fi
      ;;
    *)
      echo "⚠️  Unsupported wememo-anydoc target: ${plat}" >&2
      ;;
  esac
done
