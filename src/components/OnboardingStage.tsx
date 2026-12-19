import { useCallback, useEffect, useRef, useState } from "react";
import {
  BarChart3,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  Copy,
  ExternalLink,
  FolderOpen,
  Info,
  KeyRound,
  Loader2,
  QrCode,
  RefreshCw,
  RotateCw,
  ShieldAlert,
  ShieldCheck,
  Terminal,
} from "lucide-react";

import {
  DesktopShell,
  SessionService,
  type AppStatus,
  type KeyExtractActionResult,
  type MacPermissionsStatus,
} from "../mygo";
import { clearMessageWindowCache } from "../lib/chatWindowController";
import {
  APP_AUTHOR,
  APP_AUTHOR_EMAIL,
  APP_DISCLAIMER_ZH,
  APP_REPO_DISPLAY,
  APP_REPO_NAME,
  APP_REPO_URL,
} from "./AboutModal";
import { TrafficLights } from "./TrafficLights";

function CopyableCmdRow({
  label,
  cmd,
  badge,
}: {
  label: string;
  cmd: string;
  badge?: string;
}) {
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(cmd);
      setCopied(true);
      setTimeout(() => setCopied(false), 1800);
    } catch {
      // ignore clipboard errors
    }
  };

  return (
    <div className="space-y-1">
      <div className="flex items-center gap-1.5 text-[11px] text-[#7A5435]">
        <span>{label}</span>
        {badge && (
          <span className="px-1.5 py-px rounded bg-[#FBEBD9] text-[#A4511B] text-[10px] font-medium">
            {badge}
          </span>
        )}
      </div>
      <div className="flex items-center justify-between gap-2 bg-[#FCF8F3] border border-[#EED9C2] rounded-md px-2.5 py-1.5">
        <code className="text-[12px] font-mono text-[#1F2329] truncate select-text">{cmd}</code>
        <button
          type="button"
          onClick={() => void handleCopy()}
          className="px-2 py-0.5 rounded bg-white hover:bg-[#F5ECE0] border border-[#E5D3BE] text-[#6B4223] text-[11px] inline-flex items-center gap-1 shrink-0 transition cursor-pointer"
          title={`复制命令：${cmd}`}
        >
          {copied ? (
            <>
              <Check className="w-3 h-3 text-emerald-600" />
              <span className="text-emerald-700">已复制</span>
            </>
          ) : (
            <>
              <Copy className="w-3 h-3" />
              <span>复制</span>
            </>
          )}
        </button>
      </div>
    </div>
  );
}

export interface OnboardingStageProps {
  status: AppStatus | null;
  macPerms: MacPermissionsStatus | null;
  refreshing: boolean;
  onRefreshLive: () => void;
  onStatusRefresh: () => Promise<AppStatus | null>;
  onKeysExtracted: () => Promise<AppStatus | null>;
  onOpenGlimmer: () => void;
  onOpenAbout: () => void;
  onNotify: (tone: "ok" | "info" | "warn" | "err", text: string) => void;
}

export function OnboardingStage({
  status,
  macPerms,
  refreshing,
  onRefreshLive,
  onStatusRefresh,
  onKeysExtracted,
  onOpenGlimmer,
  onOpenAbout,
  onNotify,
}: OnboardingStageProps) {
  const [showManualCmd, setShowManualCmd] = useState(false);
  const [launchingClient, setLaunchingClient] = useState(false);
  const [copiedCmd, setCopiedCmd] = useState(false);
  const [extractingKeys, setExtractingKeys] = useState(false);
  const [extractResult, setExtractResult] = useState<KeyExtractActionResult | null>(null);
  const [fdaGuideOpened, setFdaGuideOpened] = useState(false);
  const [localMacPerms, setLocalMacPerms] = useState<MacPermissionsStatus | null>(macPerms);

  const prevFdaStateRef = useRef<string | undefined>(macPerms?.fullDiskAccess);
  const effectiveMacPerms = localMacPerms ?? macPerms;

  useEffect(() => {
    if (macPerms) {
      setLocalMacPerms(macPerms);
      prevFdaStateRef.current = macPerms.fullDiskAccess;
    }
  }, [macPerms]);

  // Gently poll client status while on onboarding screen.
  useEffect(() => {
    const timer = setInterval(() => {
      void onStatusRefresh();
    }, 3000);
    return () => clearInterval(timer);
  }, [onStatusRefresh]);

  // Re-probe macOS permissions whenever onboarding regains focus from System Settings.
  useEffect(() => {
    const onFocus = () => {
      void DesktopShell.getMacPermissions()
        .then((next) => {
          const prev = prevFdaStateRef.current;
          prevFdaStateRef.current = next.fullDiskAccess;
          setLocalMacPerms(next);
          if (next.fullDiskAccess === "granted" && prev !== "granted") {
            onRefreshLive();
          }
        })
        .catch(() => {});
    };
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, [onRefreshLive]);

  const handleLaunchClient = useCallback(async () => {
    setLaunchingClient(true);
    try {
      await SessionService.launchXingyun();
      onNotify("info", "正在唤醒三峡行云客户端…");
      setTimeout(() => void onStatusRefresh(), 1200);
    } catch (e) {
      onNotify("err", e instanceof Error ? e.message : String(e));
    } finally {
      setLaunchingClient(false);
    }
  }, [onNotify, onStatusRefresh]);

  const handleCopyCmd = useCallback(
    async (cmd: string) => {
      try {
        await navigator.clipboard.writeText(cmd);
        setCopiedCmd(true);
        setTimeout(() => setCopiedCmd(false), 1800);
      } catch {
        onNotify("warn", "剪贴板不可用，请手动选中命令复制");
      }
    },
    [onNotify],
  );

  const handleGuideFullDiskAccess = useCallback(async () => {
    try {
      setFdaGuideOpened(true);
      await DesktopShell.guideFullDiskAccess();
      onNotify(
        "info",
        "已打开系统设置与中文浮窗：进入「完全磁盘访问权限」→ 点左下角「+」→ 将浮窗中的「企微拾光」拖进访达选框即可",
      );
    } catch (e) {
      onNotify("err", e instanceof Error ? e.message : "打开系统设置授权引导失败");
    }
  }, [onNotify]);

  const handleRevealCurrentApp = useCallback(async () => {
    try {
      await DesktopShell.revealCurrentApp();
      onNotify("info", "已在访达中定位应用，可直接拖入列表或在系统设置中点击「+」选择");
    } catch (e) {
      onNotify("err", e instanceof Error ? e.message : "无法在访达中显示当前应用");
    }
  }, [onNotify]);

  const handleRelaunchApp = useCallback(async () => {
    try {
      await DesktopShell.relaunchApp();
    } catch (e) {
      onNotify("err", e instanceof Error ? e.message : "重启应用失败");
    }
  }, [onNotify]);

  const handleExtractKeysInApp = useCallback(async () => {
    if (extractingKeys) return;
    setExtractingKeys(true);
    setExtractResult(null);
    try {
      const res = await DesktopShell.extractKeysInApp();
      setExtractResult(res);
      if (res.ok) {
        clearMessageWindowCache();
        const fresh = await onKeysExtracted();
        if (fresh?.ready && !fresh.needsKey) {
          onNotify("ok", res.message || "密钥提取成功，已进入主界面");
        } else {
          onNotify("info", res.message || "密钥已提取，正在重新检测连接…");
        }
      } else if (res.canceled) {
        onNotify("info", res.message || "已取消管理员身份验证");
      } else if (res.sipBlocked) {
        await onStatusRefresh();
        onNotify("warn", "当前 Mac 已开启 SIP 调试保护，请查看下方恢复模式指引");
      } else {
        await onStatusRefresh();
        onNotify("warn", res.message || "密钥提取未完成，请检查客户端登录状态");
      }
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e);
      setExtractResult({
        ok: false,
        canceled: false,
        sipBlocked: false,
        elevatedAttempted: false,
        matched: 0,
        total: 0,
        message: msg,
      });
      onNotify("err", msg || "应用内提取密钥失败");
    } finally {
      setExtractingKeys(false);
    }
  }, [extractingKeys, onKeysExtracted, onStatusRefresh, onNotify]);

  const handleOpenContainerDir = useCallback(async () => {
    try {
      await SessionService.openWeComContainerDir();
    } catch (e) {
      onNotify("err", e instanceof Error ? e.message : String(e));
    }
  }, [onNotify]);

  const client = status?.client;
  const state = client?.state || "not_running";
  const loggedIn = Boolean(client?.loggedIn);
  const keyCmd = status?.keyExtractCmd || "sudo ./wememo --key-extract";

  const platformOs = effectiveMacPerms?.platformOs || (effectiveMacPerms?.supported ? "darwin" : "");
  const isMac = platformOs === "darwin" || Boolean(effectiveMacPerms?.supported);
  const isWindows = platformOs === "windows";
  const isLinux = platformOs === "linux";
  const fdaGranted = effectiveMacPerms?.fullDiskAccess === "granted";
  const needsFullDiskAccess =
    isMac &&
    !fdaGranted &&
    (effectiveMacPerms?.fullDiskAccess === "denied" || Boolean(effectiveMacPerms?.containerBlocked));
  const sipBlocking = Boolean(
    isMac &&
      (status?.sipBlocking ||
        extractResult?.sipBlocked ||
        (status?.needsKey && effectiveMacPerms?.sipBlocking)),
  );
  const activeProtectionKind = sipBlocking
    ? "macos_sip"
    : extractResult?.protectionKind ||
      (effectiveMacPerms?.protectionBlocking ? effectiveMacPerms.protectionKind : "");
  const canElevateInApp = Boolean(effectiveMacPerms?.canElevateInApp ?? (isMac || isWindows));

  const pillMeta =
    state === "logged_in"
      ? { dot: "bg-emerald-500", bg: "bg-emerald-50 text-emerald-700 border-emerald-200/70", text: "三峡行云 · 已登录" }
      : state === "not_logged_in"
        ? { dot: "bg-[#2683F5] animate-pulse", bg: "bg-[#EEF5FF] text-[#2683F5] border-[#C9DFFA]", text: "三峡行云 · 未登录" }
        : state === "not_installed"
          ? { dot: "bg-red-500", bg: "bg-red-50 text-red-600 border-red-200/70", text: "未检测到三峡行云客户端" }
          : { dot: "bg-amber-500", bg: "bg-amber-50 text-amber-700 border-amber-200/70", text: "三峡行云 · 未启动" };

  return (
    <main className="h-full w-full flex flex-col bg-white">
      <div className="h-[52px] shrink-0 px-4 flex items-center drag-region">
        <TrafficLights />
      </div>

      <div className="flex-1 min-h-0 overflow-y-auto thin-scroll flex flex-col items-center justify-center px-8 py-4 text-center">
        <img
          src="/icon.png"
          alt="企微拾光"
          className="w-[68px] h-[68px] mb-3 select-none pointer-events-none shrink-0"
        />
        <div className="flex items-center gap-2 mb-2">
          <h1 className="text-[20px] font-semibold tracking-tight text-[#1F2329]">企微拾光</h1>
          <span className="px-2 py-0.5 rounded-full bg-[#EEF5FF] text-[#2683F5] text-[11px] font-medium">
            原生直读
          </span>
        </div>

        <div className="flex flex-wrap items-center justify-center gap-2 mb-3.5">
          <span
            className={`inline-flex items-center gap-1.5 px-3 py-1 rounded-full border text-[12px] font-medium ${pillMeta.bg}`}
          >
            <span className={`w-1.5 h-1.5 rounded-full ${pillMeta.dot}`} />
            <span>{pillMeta.text}</span>
          </span>

          {!loggedIn && state !== "not_installed" && (
            <button
              type="button"
              onClick={() => void handleLaunchClient()}
              disabled={launchingClient}
              className="h-[28px] px-3 rounded-full border border-[#D4E3FA] bg-white hover:bg-[#F3F8FF] text-[#2683F5] text-[12px] font-medium inline-flex items-center gap-1.5 transition cursor-pointer disabled:opacity-50"
            >
              {state === "not_logged_in" ? (
                <QrCode className="w-3.5 h-3.5" />
              ) : (
                <ExternalLink className="w-3.5 h-3.5" />
              )}
              <span>
                {launchingClient
                  ? "正在启动…"
                  : state === "not_logged_in"
                    ? "前往扫码登录"
                    : "启动三峡行云"}
              </span>
            </button>
          )}
        </div>

        {!needsFullDiskAccess && !status?.needsKey && (
          <p className="text-[13px] text-[#6E7684] max-w-md leading-relaxed mb-4">
            {status?.lastError || "请先确保三峡行云已登录并加载完聊天记录，然后点击下方按钮重新检测连接。"}
          </p>
        )}

        {needsFullDiskAccess && (
          <div className="w-full max-w-lg rounded-xl border border-[#CFE0FA] bg-[#F5F9FF] p-4 mb-3.5 text-left">
            <div className="flex items-center justify-between gap-2 mb-1.5">
              <div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#1A4B96]">
                <ShieldCheck className="w-4 h-4 text-[#2683F5] shrink-0" />
                <span>需要授予「完全磁盘访问权限」</span>
              </div>
              <span
                className={`px-2 py-0.5 rounded-full text-[10.5px] font-medium shrink-0 ${
                  effectiveMacPerms?.guideActive
                    ? "bg-[#E2EEFF] text-[#1D6FD8]"
                    : "bg-amber-50 text-amber-700 border border-amber-200/80"
                }`}
              >
                {effectiveMacPerms?.guideActive ? "拖拽引导已开启" : "待授权"}
              </span>
            </div>
            <p className="text-[12px] text-[#4A6182] leading-relaxed mb-2">
              macOS 默认阻止读取三峡行云本地容器目录。点击下方按钮将打开系统设置并弹出中文置顶拖拽浮窗，请按以下 3 步授权：
            </p>
            <div className="rounded-lg bg-white/90 border border-[#D8E5F8] px-3 py-2 mb-3 text-[11.5px] text-[#324D73] leading-relaxed space-y-1">
              <div><strong>①</strong> 若系统设置停在「隐私与安全」，先点进 <strong>「完全磁盘访问权限」</strong>；</div>
              <div><strong>②</strong> 点击列表左下角 <code className="font-mono px-1 py-0.5 rounded bg-[#EDF3FC] text-[#1D5BB8] font-semibold">+</code> 按钮展开访达文件选框（macOS 27+ 已不允许直接向列表拖拽）；</div>
              <div><strong>③</strong> 将浮窗中的 <strong>「{effectiveMacPerms?.appBundleName || "企微拾光.app"}」</strong> 拖进弹出的访达选框并点「打开」（旧版 macOS 也可直接拖入列表）。</div>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <button
                type="button"
                onClick={() => void handleGuideFullDiskAccess()}
                className="h-8.5 px-3.5 rounded-[8px] bg-[#2683F5] hover:bg-[#1A73E8] text-white text-[12.5px] font-medium inline-flex items-center gap-1.5 shadow-2xs transition cursor-pointer"
              >
                <ExternalLink className="w-3.5 h-3.5" />
                <span>{effectiveMacPerms?.guideActive || fdaGuideOpened ? "重新打开拖拽引导" : "前往授权（弹出拖拽引导）"}</span>
              </button>
              <button
                type="button"
                onClick={() => void handleRevealCurrentApp()}
                className="h-8.5 px-3 rounded-[8px] border border-[#C8D9F4] bg-white hover:bg-[#EEF5FF] text-[#1D5BB8] text-[12px] font-medium inline-flex items-center gap-1.5 transition cursor-pointer"
              >
                <FolderOpen className="w-3.5 h-3.5" />
                <span>在访达中显示应用</span>
              </button>
              {(fdaGuideOpened || effectiveMacPerms?.guideActive) && (
                <button
                  type="button"
                  onClick={() => void handleRelaunchApp()}
                  className="h-8.5 px-3 rounded-[8px] border border-[#C8D9F4] bg-white hover:bg-[#EEF5FF] text-[#1D5BB8] text-[12px] font-medium inline-flex items-center gap-1.5 transition cursor-pointer"
                >
                  <RotateCw className="w-3.5 h-3.5" />
                  <span>授权后重启生效</span>
                </button>
              )}
            </div>
          </div>
        )}

        {isMac && fdaGranted && status?.needsKey && (
          <div className="w-full max-w-lg rounded-lg border border-emerald-200/80 bg-emerald-50/70 px-3.5 py-2 mb-3 flex items-center gap-2 text-left text-[12px] text-emerald-800">
            <CheckCircle2 className="w-4 h-4 text-emerald-600 shrink-0" />
            <span>已获得完全磁盘访问权限，继续完成下方一次性密钥提取即可。</span>
          </div>
        )}

        {status?.needsKey && !needsFullDiskAccess && (
          activeProtectionKind === "macos_sip" ? (
            <div className="w-full max-w-lg rounded-xl border border-[#F3D7B6] bg-[#FFF9F2] p-4 mb-4 text-left">
              <div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#9A4E1C] mb-1.5">
                <ShieldAlert className="w-4 h-4 text-[#D97736] shrink-0" />
                <span>当前 Mac 已开启 SIP 防护，请按以下 3 步临时关闭调试保护</span>
              </div>
              <p className="text-[12px] text-[#7A4B28] leading-relaxed mb-2.5">
                三峡行云受 macOS 系统安全策略保护，开启 SIP（系统完整性保护）时系统会阻止读取密钥。完成一次性授权缓存后，可随时恢复 SIP。
              </p>
              <div className="rounded-lg bg-white/90 border border-[#F1DEC8] p-3 mb-3 text-[11.5px] text-[#6B4223] space-y-2.5">
                <div className="rounded-lg bg-[#FFF3E0] border border-[#F0BC7A] p-2.5 space-y-2 shadow-[0_1px_2px_rgba(180,83,9,0.06)]">
                  <div className="flex items-center gap-1.5 text-[12px] font-semibold text-[#9A3412]">
                    <span className="inline-flex items-center justify-center w-4 h-4 rounded-full bg-[#EA580C] text-white text-[10.5px] font-bold shrink-0">1</span>
                    <span>如何进入 macOS 恢复模式并打开终端（关键步骤）</span>
                  </div>
                  <div className="space-y-1.5 text-[11.5px] text-[#7C2D12] leading-relaxed">
                    <div className="rounded-md bg-white/85 border border-[#F5D3A6] px-2.5 py-1.5">
                      <div className="font-semibold text-[#9A3412] mb-0.5">Apple 芯片（M 系列 Mac）</div>
                      <div>
                        <strong>先彻底关机</strong>（不要点重启）→ <strong>一直长按开机键不松手</strong>，直到屏幕出现「<strong>正在载入启动选项</strong>」再松开 → 点「<strong>选项 → 继续</strong>」→ 顶部菜单栏打开「<strong>实用工具 → 终端</strong>」。
                      </div>
                    </div>
                    <div className="rounded-md bg-white/75 border border-[#F5D3A6] px-2.5 py-1.5">
                      <div className="font-semibold text-[#9A3412] mb-0.5">Intel 芯片 Mac</div>
                      <div>
                        重启电脑并<strong>立即长按 <code className="font-mono px-1 rounded bg-[#FFF0DB]">⌘ + R</code></strong>，直到出现 Apple 标志或旋转地球 → 顶部菜单栏打开「<strong>实用工具 → 终端</strong>」。
                      </div>
                    </div>
                  </div>
                </div>

                <div className="space-y-2 pt-1 border-t border-[#F4E6D6]">
                  <div className="font-medium text-[#7A3F16]">第 2 步 · 在恢复模式终端输入以下命令并回车</div>
                  <CopyableCmdRow
                    label="仅关闭调试限制（保留其余 SIP 系统安全保护）"
                    badge="推荐"
                    cmd="csrutil enable --without debug"
                  />
                  <CopyableCmdRow
                    label="或完整关闭 SIP（如上面命令提示不支持时使用）"
                    cmd="csrutil disable"
                  />
                  <CopyableCmdRow label="执行成功后重启回到 macOS" cmd="reboot" />
                </div>

                <div className="space-y-1.5 pt-1 border-t border-[#F4E6D6]">
                  <div className="font-medium text-[#7A3F16]">第 3 步 · 缓存密钥后随时恢复保护（可选）</div>
                  <div>回到桌面点击下方一键提取并成功进入主界面后，密钥会永久缓存；之后随时可再进恢复模式执行：</div>
                  <CopyableCmdRow label="重新开启完整 SIP 防护" cmd="csrutil enable" />
                </div>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  onClick={() => void handleExtractKeysInApp()}
                  disabled={extractingKeys}
                  className="h-8.5 px-3.5 rounded-[8px] bg-[#D97736] hover:bg-[#C36527] text-white text-[12px] font-medium inline-flex items-center gap-1.5 shadow-2xs transition cursor-pointer disabled:opacity-55"
                >
                  {extractingKeys ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <KeyRound className="w-3.5 h-3.5" />}
                  <span>{extractingKeys ? "正在验证提取…" : "已放行 SIP，立即管理员密码提取"}</span>
                </button>
              </div>
            </div>
          ) : activeProtectionKind === "windows_uac_or_av" ? (
            <div className="w-full max-w-lg rounded-xl border border-[#F3D7B6] bg-[#FFF9F2] p-4 mb-4 text-left">
              <div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#9A4E1C] mb-1.5">
                <ShieldAlert className="w-4 h-4 text-[#D97736] shrink-0" />
                <span>Windows 进程内存读取被安全策略拦截</span>
              </div>
              <p className="text-[12px] text-[#7A4B28] leading-relaxed mb-2.5">
                {extractResult?.message || "Windows 普通模式下通常无需额外配置即可自动提取；当前读取被拒绝，常见原因是三峡行云以管理员身份运行或被安全软件拦截。"}
              </p>
              <div className="rounded-lg bg-white/90 border border-[#F1DEC8] p-3 mb-3 text-[11.5px] text-[#6B4223] space-y-1.5">
                <div>1. 确认已允许应用内弹出的 <strong>Windows 管理员 UAC 授权提示</strong>。</div>
                <div>2. 或退出三峡行云并以<strong>普通用户身份</strong>重新启动后再重试一键提取。</div>
                <div>3. 若安装了 Windows 安全中心 / 火绒 / 360 / 企业 EDR，请将「企微拾光」临时加入白名单，待密钥缓存后即可恢复防护。</div>
              </div>
              <button
                type="button"
                onClick={() => void handleExtractKeysInApp()}
                disabled={extractingKeys}
                className="h-8.5 px-3.5 rounded-[8px] bg-[#2683F5] hover:bg-[#1A73E8] text-white text-[12px] font-medium inline-flex items-center gap-1.5 transition cursor-pointer disabled:opacity-55"
              >
                {extractingKeys ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <KeyRound className="w-3.5 h-3.5" />}
                <span>{extractingKeys ? "正在尝试提取…" : "重新一键提取（必要时自动弹出 UAC）"}</span>
              </button>
            </div>
          ) : activeProtectionKind === "linux_yama" || activeProtectionKind === "linux_uos" ? (
            <div className="w-full max-w-lg rounded-xl border border-[#F3D7B6] bg-[#FFF9F2] p-4 mb-4 text-left">
              <div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#9A4E1C] mb-1.5">
                <ShieldAlert className="w-4 h-4 text-[#D97736] shrink-0" />
                <span>
                  {activeProtectionKind === "linux_uos"
                    ? "统信 UOS / Linux 进程读取受安全策略限制"
                    : "Linux Yama ptrace 保护限制了进程内存读取"}
                </span>
              </div>
              <p className="text-[12px] text-[#7A4B28] leading-relaxed mb-2.5">
                {extractResult?.message || effectiveMacPerms?.protectionSummary || "当前 Linux 内核限制了普通用户读取同用户进程内存（/proc/<pid>/mem）。"}
              </p>
              <div className="rounded-lg bg-white/90 border border-[#F1DEC8] p-3 mb-3 text-[11.5px] text-[#6B4223] space-y-2.5">
                {activeProtectionKind === "linux_uos" && (
                  <div>· <strong>统信 UOS 用户</strong>：请先在「控制中心 → 通用 → 开发者模式」中开启开发者模式。</div>
                )}
                <CopyableCmdRow
                  label="方式一 · 临时放行 yama/ptrace_scope（重启自动恢复）"
                  badge="推荐"
                  cmd="sudo sysctl -w kernel.yama.ptrace_scope=0"
                />
                <CopyableCmdRow
                  label="方式二 · 直接在终端一次性提权缓存密钥"
                  cmd={keyCmd}
                />
              </div>
              {canElevateInApp && (
                <button
                  type="button"
                  onClick={() => void handleExtractKeysInApp()}
                  disabled={extractingKeys}
                  className="h-8.5 px-3.5 rounded-[8px] bg-[#2683F5] hover:bg-[#1A73E8] text-white text-[12px] font-medium inline-flex items-center gap-1.5 transition cursor-pointer disabled:opacity-55"
                >
                  {extractingKeys ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <KeyRound className="w-3.5 h-3.5" />}
                  <span>{extractingKeys ? "正在等待系统密码验证…" : "弹出系统管理员密码验证并提取"}</span>
                </button>
              )}
            </div>
          ) : (
            <div className="w-full max-w-lg rounded-xl border border-[#DCE6F5] bg-[#F8FAFD] p-4 mb-4 text-left">
              <div className="flex items-center gap-1.5 text-[13px] font-semibold text-[#1F2329] mb-1">
                <KeyRound className="w-4 h-4 text-[#2683F5] shrink-0" />
                <span>一次性只读提取本机数据库密钥</span>
              </div>
              <p className="text-[12px] text-[#5B6777] leading-relaxed mb-3">
                {isMac
                  ? "点击下方按钮将在应用内弹出系统管理员密码验证，自动提取并缓存本地密钥，无需打开终端，之后日常浏览永久免密。"
                  : isWindows
                    ? "Windows 普通用户下可直接只读提取（若行云以管理员运行则会自动呼出系统 UAC 授权提示），完成后永久免密。"
                    : isLinux && canElevateInApp
                      ? "点击下方按钮将通过系统 Polkit 管理员密码弹窗自动完成只读密钥提取，无需手动打开终端。"
                      : "点击下方按钮将直接以只读方式提取并缓存本地数据库密钥，完成后自动载入全部聊天记录。"}
              </p>

              {isLinux && effectiveMacPerms?.protectionSummary && (
                <div className="rounded-lg border border-[#E2EAF5] bg-white px-3 py-1.5 mb-2.5 text-[11.5px] text-[#5B6777]">
                  {effectiveMacPerms.protectionSummary}
                </div>
              )}

              {canElevateInApp && (
                <div className="flex flex-wrap items-center gap-2 mb-2.5">
                  <button
                    type="button"
                    onClick={() => void handleExtractKeysInApp()}
                    disabled={extractingKeys || refreshing}
                    className="h-9 px-4 rounded-[8px] bg-[#2683F5] hover:bg-[#1A73E8] disabled:bg-[#93C0FA] text-white text-[13px] font-medium inline-flex items-center gap-2 shadow-2xs transition cursor-pointer disabled:cursor-default"
                  >
                    {extractingKeys ? (
                      <Loader2 className="w-4 h-4 animate-spin" />
                    ) : (
                      <KeyRound className="w-4 h-4" />
                    )}
                    <span>
                      {extractingKeys
                        ? "正在等待系统验证并提取密钥…"
                        : isMac
                          ? "管理员密码验证并提取密钥"
                          : isLinux && !effectiveMacPerms?.isRoot
                            ? "管理员密码验证并提取密钥"
                            : "一键提取本地密钥"}
                    </span>
                  </button>
                </div>
              )}

              {extractResult && !extractResult.ok && !extractResult.canceled && (
                <div className="rounded-lg border border-amber-200 bg-amber-50/80 px-3 py-2 mb-2.5 text-[11.5px] text-amber-800 leading-relaxed">
                  {extractResult.message}
                </div>
              )}

              <div>
                <button
                  type="button"
                  onClick={() => setShowManualCmd((v) => !v)}
                  className="inline-flex items-center gap-1 text-[11.5px] text-[#7A828F] hover:text-[#2683F5] transition cursor-pointer"
                >
                  <Terminal className="w-3 h-3" />
                  <span>{showManualCmd ? "收起手动终端命令" : "改用手动终端命令（高级）"}</span>
                  {showManualCmd ? <ChevronUp className="w-3 h-3" /> : <ChevronDown className="w-3 h-3" />}
                </button>
                {showManualCmd && (
                  <div className="mt-2 flex items-center justify-between gap-2 bg-white border border-[#E1E6EE] rounded-lg px-3 py-2">
                    <code className="text-[11.5px] font-mono text-[#1F2329] truncate select-text">{keyCmd}</code>
                    <button
                      type="button"
                      onClick={() => void handleCopyCmd(keyCmd)}
                      className="px-2 py-1 rounded-md bg-[#F2F4F7] hover:bg-[#E7ECF4] text-[#4E5969] hover:text-[#1F2329] text-[11.5px] inline-flex items-center gap-1 shrink-0 transition cursor-pointer"
                      title="复制命令"
                    >
                      {copiedCmd ? (
                        <>
                          <Check className="w-3.5 h-3.5 text-emerald-600" />
                          <span className="text-emerald-700">已复制</span>
                        </>
                      ) : (
                        <>
                          <Copy className="w-3.5 h-3.5" />
                          <span>复制</span>
                        </>
                      )}
                    </button>
                  </div>
                )}
              </div>
            </div>
          )
        )}

        <div className="flex flex-wrap items-center justify-center gap-2.5">
          <button
            type="button"
            onClick={onRefreshLive}
            disabled={refreshing || extractingKeys}
            className={`h-9.5 px-5 rounded-[8px] text-[13px] font-medium inline-flex items-center gap-2 transition cursor-pointer disabled:cursor-default ${
              needsFullDiskAccess || status?.needsKey
                ? "border border-[#D4DCE8] bg-white hover:bg-[#F5F8FC] hover:border-[#BAC8DC] disabled:opacity-55 text-[#1F2329]"
                : "bg-[#2683F5] hover:bg-[#1A73E8] disabled:bg-[#93C0FA] text-white shadow-xs"
            }`}
          >
            <RefreshCw className={`w-4 h-4 ${refreshing ? "animate-spin" : ""}`} />
            <span>{refreshing ? "正在检测连接…" : "重新检测连接"}</span>
          </button>
        </div>
      </div>

      <div className="pt-2 pb-5 shrink-0 flex flex-col items-center gap-2.5">
        <div className="flex items-center justify-center gap-3">
          <button
            type="button"
            onClick={() => void handleOpenContainerDir()}
            className="px-3.5 py-1.5 rounded-full border border-[#E6EBF2] hover:border-[#CBD6E6] bg-[#FAFBFD] hover:bg-[#F2F5FA] text-[12px] text-[#646A73] hover:text-[#1F2329] inline-flex items-center gap-1.5 transition cursor-pointer"
          >
            <FolderOpen className="w-3.5 h-3.5" />
            <span>查看行云目录</span>
          </button>
          <button
            type="button"
            onClick={onOpenGlimmer}
            className="px-3.5 py-1.5 rounded-full border border-[#E6EBF2] hover:border-[#CBD6E6] bg-[#FAFBFD] hover:bg-[#F2F5FA] text-[12px] text-[#646A73] hover:text-[#1F2329] inline-flex items-center gap-1.5 transition cursor-pointer"
          >
            <BarChart3 className="w-3.5 h-3.5" />
            <span>预览拾光</span>
          </button>
          <button
            type="button"
            onClick={onOpenAbout}
            className="px-3.5 py-1.5 rounded-full border border-[#E6EBF2] hover:border-[#CBD6E6] bg-[#FAFBFD] hover:bg-[#F2F5FA] text-[12px] text-[#646A73] hover:text-[#1F2329] inline-flex items-center gap-1.5 transition cursor-pointer"
          >
            <Info className="w-3.5 h-3.5" />
            <span>关于 {APP_REPO_NAME}</span>
          </button>
        </div>
        <div className="text-[11px] text-[#98A1AE] select-text">
          {APP_REPO_NAME} · 作者：{APP_AUTHOR} ({APP_AUTHOR_EMAIL}) ·{" "}
          <a
            href={APP_REPO_URL}
            target="_blank"
            rel="noopener noreferrer"
            className="text-[#6D8AB8] hover:text-[#2683F5] hover:underline transition"
          >
            {APP_REPO_DISPLAY}
          </a>{" "}
          · {APP_DISCLAIMER_ZH}
        </div>
      </div>
    </main>
  );
}
