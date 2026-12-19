; WeMemo (企微拾光) NSIS Installer Metadata & Branding
; Embedded into the Windows self-extracting installer (wememo-setup-*.exe)
; when built with makensis.

BrandingText "WeMemo · Quant <pengzhia@gmail.com> · 仅供学习研究，严禁商用"

VIProductVersion "0.0.2.0"
VIFileVersion "0.0.2.0"
VIAddVersionKey /LANG=${LANG_ENGLISH} "ProductName" "企微拾光 (WeMemo)"
VIAddVersionKey /LANG=${LANG_ENGLISH} "CompanyName" "Quant <pengzhia@gmail.com>"
VIAddVersionKey /LANG=${LANG_ENGLISH} "FileDescription" "WeMemo (企微拾光) Windows Installer"
VIAddVersionKey /LANG=${LANG_ENGLISH} "FileVersion" "0.0.2"
VIAddVersionKey /LANG=${LANG_ENGLISH} "ProductVersion" "0.0.2"
VIAddVersionKey /LANG=${LANG_ENGLISH} "LegalCopyright" "Copyright (c) 2026 Quant <pengzhia@gmail.com>. 仅供学习研究使用，严禁作为商业用途"
VIAddVersionKey /LANG=${LANG_ENGLISH} "Comments" "Author: Quant <pengzhia@gmail.com> | https://github.com/Quantatirsk/WeMemo | For learning and research purposes only. Commercial use is strictly prohibited."

!macro customUnInstall
  ; Always remove WeMemo's private llama-server runtime (~25 MB).
  ; Shared model weights under %USERPROFILE%\.cache\huggingface or .cache\modelscope are never touched here.
  RMDir /r "$LOCALAPPDATA\WeMemo\local-ai\runtime"
  RMDir "$LOCALAPPDATA\WeMemo\local-ai"

  ; Ask interactively whether to also remove WeMemo's app data (config, mirror cache, KG database).
  ; Silent uninstalls (/S) default to IDNO to preserve user data across upgrades.
  IfSilent wememo_skip_userdata
  MessageBox MB_YESNO|MB_ICONQUESTION "是否同时删除企微拾光的本地缓存、配置文件与知识图谱数据库？$\r$\n（共享模型目录 .cache\huggingface 不会被删除，如需释放可在卸载前或手动清理）" /SD IDNO IDNO wememo_skip_userdata
  RMDir /r "$LOCALAPPDATA\WeMemo"
wememo_skip_userdata:
!macroend
