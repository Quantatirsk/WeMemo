import { useCallback, useState } from "react";

import { NativeService, type AppStatus } from "../mygo";

function toErrMessage(err: unknown, fallback: string): string {
  if (err instanceof Error && err.message) return err.message;
  const s = String(err || "").trim();
  return s || fallback;
}

export interface UseDataSourceActionsOptions {
  disabled?: boolean;
  onStatusChanged: (next: AppStatus) => void;
  onNotify: (tone: "ok" | "err" | "info", text: string) => void;
  onAfterOfflineSwitch?: () => void;
}

/**
 * Shared data-source switching workflow used by App and OfflineBundleModal:
 * - switchToLive()
 * - switchToOffline(dir, successMessage?)
 * - pickAndSwitchOffline(successMessage?) — opens OS folder picker, validates manifest, switches
 */
export function useDataSourceActions({
  disabled = false,
  onStatusChanged,
  onNotify,
  onAfterOfflineSwitch,
}: UseDataSourceActionsOptions) {
  const [switching, setSwitching] = useState(false);
  const [pickingDir, setPickingDir] = useState(false);

  const switchToLive = useCallback(async () => {
    if (switching || disabled) return;
    setSwitching(true);
    try {
      const next = await NativeService.switchDataSource("live", "");
      onStatusChanged(next);
      onNotify("ok", "已切回实时直读本地行云");
    } catch (e) {
      onNotify("err", toErrMessage(e, "切回实时直读失败"));
    } finally {
      setSwitching(false);
    }
  }, [switching, disabled, onStatusChanged, onNotify]);

  const switchToOffline = useCallback(
    async (dir: string, okText = "已切换至离线副本只读模式") => {
      if (switching || disabled) return;
      setSwitching(true);
      try {
        const next = await NativeService.switchDataSource("offline", dir);
        onStatusChanged(next);
        onNotify("ok", okText);
        onAfterOfflineSwitch?.();
      } catch (e) {
        onNotify("err", toErrMessage(e, "切换离线副本失败"));
      } finally {
        setSwitching(false);
      }
    },
    [switching, disabled, onStatusChanged, onNotify, onAfterOfflineSwitch],
  );

  const pickAndSwitchOffline = useCallback(
    async (okText = "已加载离线数据副本") => {
      if (switching || disabled || pickingDir) return;
      setPickingDir(true);
      let picked = "";
      try {
        picked = (await NativeService.pickOfflineDirectory("open"))?.trim() || "";
      } catch (e) {
        onNotify("err", toErrMessage(e, "打开目录选择器失败"));
        return;
      } finally {
        setPickingDir(false);
      }

      if (!picked) return;

      setSwitching(true);
      try {
        const manifest = await NativeService.inspectOfflineBundle(picked);
        if (!manifest) {
          throw new Error("所选目录不是有效的离线数据副本");
        }
        const next = await NativeService.switchDataSource("offline", picked);
        onStatusChanged(next);
        onNotify("ok", okText);
        onAfterOfflineSwitch?.();
      } catch (e) {
        onNotify("err", toErrMessage(e, "所选目录不是有效的离线数据副本"));
      } finally {
        setSwitching(false);
      }
    },
    [switching, disabled, pickingDir, onStatusChanged, onNotify, onAfterOfflineSwitch],
  );

  return {
    switching,
    pickingDir,
    setPickingDir,
    switchToLive,
    switchToOffline,
    pickAndSwitchOffline,
  };
}
