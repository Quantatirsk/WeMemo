#!/usr/bin/env bash
set -euo pipefail

# WeMemo (企微拾光) 多端多架构统一安装包打包脚本（仅输出各平台标准安装包，不保留裸二进制）
#
# 产物规范：
#   - macOS (arm64 / amd64)   : wememo-<ver>-<arch>.dmg
#   - Windows (amd64 / arm64) : wememo-setup-<ver>-<arch>.exe（NSIS 自解压安装向导）
#   - Linux (arm64 / amd64)   : wememo_<ver>_<arch>.deb + wememo-<ver>-1.<rpm-arch>.rpm
#
# 用法：
#   ./scripts/build-all.sh                         # 清理旧产物并构建全部 6 个平台的安装包
#   ./scripts/build-all.sh darwin/arm64,windows/amd64  # 仅构建指定平台（逗号分隔）
#   SKIP_CLEAN=1 ./scripts/build-all.sh            # 保留 build/ 下其他平台旧产物

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
APP_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
OUT_DIR="${APP_DIR}/build"
MYGO_CLI_PKG="github.com/egoist/mygo/cmd/mygo@v1.0.0-beta.13"

DEFAULT_PLATFORMS="darwin/arm64,darwin/amd64,windows/amd64,windows/arm64,linux/arm64,linux/amd64"
PLATFORMS="${1:-${DEFAULT_PLATFORMS}}"
VERSION="$(grep -E 'version:' "${APP_DIR}/mygo.config.ts" | head -n1 | sed -E 's/.*"([^"]+)".*/\1/')"
SLUG="$(grep -E 'slug:' "${APP_DIR}/mygo.config.ts" | head -n1 | sed -E 's/.*"([^"]+)".*/\1/')"
: "${VERSION:=0.0.2}"
: "${SLUG:=wememo}"

# 若目标包含 Windows，要求存在 makensis 以生成标准 NSIS 自解压安装包
if [[ ",${PLATFORMS}," == *",windows/"* ]] && ! command -v makensis >/dev/null 2>&1; then
  echo "❌ 构建 Windows 自解压安装包需要 makensis（NSIS），请先安装：" >&2
  echo "   macOS : brew install makensis" >&2
  echo "   Linux : sudo apt install nsis" >&2
  exit 1
fi

# 校验每个目标平台内置的 RelateDB、wememo-anydoc 与 wememo-agent 是否就绪
ensure_bundled_engines() {
  local missing_relate=0
  local missing_anydoc=()
  local missing_agent=()
  IFS=',' read -r -a _plats <<< "${PLATFORMS}"
  for plat in "${_plats[@]}"; do
    local pdir="${plat/\//-}"
    local ext=""
    [[ "${plat}" == windows/* ]] && ext=".exe"
    if [[ ! -f "${APP_DIR}/resources/${pdir}/relate${ext}" ]]; then
      missing_relate=1
    fi
    if [[ ! -f "${APP_DIR}/resources/${pdir}/wememo-anydoc${ext}" ]]; then
      missing_anydoc+=("${plat}")
    fi
    local agent_bin="${APP_DIR}/resources/${pdir}/wememo-agent${ext}"
    if [[ ! -f "${agent_bin}" ]] || [[ -n "$(find "${APP_DIR}/tools/wememo-agent/src" "${APP_DIR}/tools/wememo-agent/package.json" -newer "${agent_bin}" 2>/dev/null | head -n 1)" ]]; then
      missing_agent+=("${plat}")
    fi
  done

  if [[ "${missing_relate}" == "1" ]]; then
    echo "📦 检测到部分平台缺少内置 RelateDB，自动运行 fetch-relate.sh 拉齐..."
    "${SCRIPT_DIR}/fetch-relate.sh" "v1.7.0" "${PLATFORMS}"
  fi
  if [[ "${#missing_anydoc[@]}" -gt 0 ]]; then
    local joined
    joined="$(IFS=','; echo "${missing_anydoc[*]}")"
    echo "📦 检测到平台 [${joined}] 缺少内置 wememo-anydoc，自动编译..."
    "${SCRIPT_DIR}/build-anydoc.sh" "${joined}"
  fi
  if [[ "${#missing_agent[@]}" -gt 0 ]]; then
    local joined
    joined="$(IFS=','; echo "${missing_agent[*]}")"
    echo "📦 检测到平台 [${joined}] 缺少内置 wememo-agent，自动编译..."
    "${SCRIPT_DIR}/build-agent.sh" "${joined}"
  fi
}

ensure_bundled_engines

echo "============================================================"
echo "  WeMemo (企微拾光) v${VERSION} 多端多架构安装包构建"
echo "  目标平台：${PLATFORMS}"
echo "  输出模式：仅标准安装包 (.dmg / NSIS setup.exe / .deb / .rpm)"
echo "  输出目录：${OUT_DIR}"
echo "============================================================"

if [[ "${SKIP_CLEAN:-0}" != "1" ]]; then
  echo "[1/5] 清理旧构建产物..."
  rm -rf "${OUT_DIR}"
  rm -f "${APP_DIR}/${SLUG}" "${APP_DIR}/${SLUG}.exe"
fi
mkdir -p "${OUT_DIR}"

echo "[2/5] 生成 TypeScript 绑定并构建前端产物..."
(
  cd "${APP_DIR}"
  bun run generate
  bun run build:web
)

echo "[3/5] 执行 MyGo 多端安装包构建..."
(
  cd "${APP_DIR}"
  GOROOT_BIN="$(go env GOROOT)/bin"
  export PATH="${GOROOT_BIN}:${PATH}"
  MYGO_MOD_VER="${MYGO_CLI_PKG##*@}"
  MYGO_CACHED_DIR="$(go env GOMODCACHE)/github.com/egoist/mygo@${MYGO_MOD_VER}"
  if [[ -d "${MYGO_CACHED_DIR}/cmd/mygo" ]]; then
    GOPROXY=off go -C "${MYGO_CACHED_DIR}" run ./cmd/mygo build \
      -platform "${PLATFORMS}" \
      -skip-build-command \
      "${APP_DIR}"
  else
    go run "${MYGO_CLI_PKG}" build \
      -platform "${PLATFORMS}" \
      -skip-build-command \
      "${APP_DIR}"
  fi
)

echo "[4/5] 清理裸二进制与中间文件，仅保留标准安装包..."
for platform_dir in "${OUT_DIR}"/*; do
  [[ -d "${platform_dir}" ]] || continue
  rm -f "${platform_dir}/.mygo-files"
  for entry in "${platform_dir}"/*; do
    [[ -e "${entry}" ]] || continue
    base="$(basename "${entry}")"
    case "${base}" in
      *.dmg|*-setup-*.exe|*.deb|*.rpm)
        # 保留标准安装包
        ;;
      *)
        rm -rf "${entry}"
        ;;
    esac
  done
done

echo "[5/5] 生成安装包 SHA-256 校验清单..."
SUM_FILE="${OUT_DIR}/SHA256SUMS.txt"
rm -f "${SUM_FILE}"
(
  cd "${OUT_DIR}"
  find . -maxdepth 2 -type f \( \
    -name "*.dmg" -o \
    -name "*-setup-*.exe" -o \
    -name "*.deb" -o \
    -name "*.rpm" \
  \) | sort | while read -r rel; do
    clean_rel="${rel#./}"
    shasum -a 256 "${clean_rel}" >> "${SUM_FILE}"
  done
)

echo ""
echo "✅ 全部安装包构建完成！产物汇总："
echo "------------------------------------------------------------"
(
  cd "${OUT_DIR}"
  find . -maxdepth 2 -type f \( \
    -name "*.dmg" -o \
    -name "*-setup-*.exe" -o \
    -name "*.deb" -o \
    -name "*.rpm" \
  \) | sort | while read -r item; do
    size="$(du -sh "${item}" | awk '{print $1}')"
    printf "  %-8s %s\n" "${size}" "${item#./}"
  done
)
echo "------------------------------------------------------------"
echo "校验文件：${SUM_FILE}"
