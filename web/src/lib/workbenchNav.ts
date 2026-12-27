// 任务工作台的进入与返回衔接（008 T753 / FR-701）。
//
// 看板与工作台是两份同源文档：看板进入工作台前把来源页面记在 sessionStorage，
// 工作台顶栏的「网关管理」回到这个页面（工作台一侧由补丁 0018-gui-tgw-topbar 读取同一个键）。

/** 记住来源页面用的会话存储键。 */
export const WORKBENCH_RETURN_KEY = 'tgw.workbench.return';

/** 工作台界面的地址：与看板同源。 */
export const WORKBENCH_URL = '/workbench/';

/** 看板路由里的工作台入口页：未启用、启动中或不可用时显示启用与修复说明。 */
export const WORKBENCH_ENTRY = '/workbench';

/** 是否是看板自己的页面地址：以单个 / 开头，不是工作台入口页或工作台文档。 */
export function isGatewayPath(path: string): boolean {
  return path.startsWith('/') && !path.startsWith('//') && !/^\/workbench(?:\/|$|[?#])/.test(path);
}

/** 记住来源页面（路径、查询串与锚点）；当前不是看板页面时不覆盖原来的记录。 */
export function rememberGatewayPath(loc: Pick<Location, 'pathname' | 'search' | 'hash'>): void {
  if (!isGatewayPath(loc.pathname)) return;
  try {
    sessionStorage.setItem(WORKBENCH_RETURN_KEY, loc.pathname + loc.search + loc.hash);
  } catch {
    // 存不了（隐私模式等）就按默认回总览，不影响进入工作台。
  }
}

/** 工作台「网关管理」应返回的看板地址；没有记录或记录无效时回总览。 */
export function gatewayReturnPath(): string {
  try {
    const saved = sessionStorage.getItem(WORKBENCH_RETURN_KEY) ?? '';
    if (isGatewayPath(saved)) return saved;
  } catch {
    // 读不到就回总览。
  }
  return '/';
}
