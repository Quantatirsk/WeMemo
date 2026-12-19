const AUTHOR = "Quant";
const AUTHOR_EMAIL = "pengzhia@gmail.com";
const PUBLISHER = `${AUTHOR} <${AUTHOR_EMAIL}>`;
const COPYRIGHT = `Copyright © 2026 ${PUBLISHER}. 仅供学习研究使用，严禁作为商业用途`;

export default {
  name: "企微拾光",
  slug: "wememo",
  identifier: "com.wememo.desktop",
  version: "0.0.2",
  publisher: PUBLISHER,
  copyright: COPYRIGHT,
  license: "LicenseRef-WeMemo-NonCommercial",
  icon: "resources/icon.png",
  macos: {
    ...(process.env.WEMEMO_MACOS_SIGNING_IDENTITY
      ? { signingIdentity: process.env.WEMEMO_MACOS_SIGNING_IDENTITY }
      : {}),
    infoPlist: {
      CFBundleGetInfoString: `企微拾光 (WeMemo) 0.0.2 · ${PUBLISHER} · 仅供学习研究使用，严禁作为商业用途`,
    },
  },
  windows: {
    icon: "resources/icon-windows.ico",
    installDirName: "WeMemo",
    installerInclude: "resources/installer.nsh",
    ...(process.env.WEMEMO_WINDOWS_CERT ? { certificate: process.env.WEMEMO_WINDOWS_CERT } : {}),
  },
  linux: {
    command: "wememo",
    formats: ["deb", "rpm"],
    maintainer: PUBLISHER,
    comment: `WeMemo (企微拾光) — 本地只读消息浏览与拾光洞察工具 (${PUBLISHER}，仅供学习研究使用，严禁作为商业用途)`,
  },
  resourcesExclude: [
    "icon.png",
    "icon-windows.ico",
    "icon-taskbar.png",
    "icon-tray-template.png",
    "fallback.html",
    "installer.nsh",
  ],
  devUrl: "http://localhost:5179",
  devCommand: "bun run dev:web",
  buildCommand: "bun run build:web",
  frontendDist: "dist",
  bindings: "src/mygo.ts",
  out: "build",
};
