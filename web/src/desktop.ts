// 只用于切换桌面入口的显示方式。权限和会话仍由网关校验。
export function isDesktopShell() {
  return document.querySelector('meta[name="tgw-desktop"][content="1"]') !== null;
}
