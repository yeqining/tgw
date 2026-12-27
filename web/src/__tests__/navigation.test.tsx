import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { App as AntApp, ConfigProvider } from 'antd';
import App from '../App';
import { api } from '../api';
import type { Session, WorkbenchStatus } from '../api/types';
import { WORKBENCH_RETURN_KEY } from '../lib/workbenchNav';
import { STARTING_POLL_MS } from '../pages/Workbench';

// 008 T753（FR-701 修订）：网关管理与任务工作台共用同一条顶栏——品牌与「网关管理」「任务工作台」模式切换器；
// 侧栏只列网关管理的页面（不再有任务工作台）；就绪时点顶栏入口直接整页进入 /workbench/，未启用时进看板的入口页；
// 进入工作台前记住来源页面，供工作台的「网关管理」返回。
// 宽屏（1440）用侧栏导航，窄屏（390）用抽屉导航，两种宽度下顶栏与导航都可用。

const session: Session = {
  token: 't',
  version: '0.5.0',
  listenAddress: '127.0.0.1',
  listenPort: 8787,
  isLoopback: true,
  restartRequired: false,
};
const stopped: WorkbenchStatus = {
  state: 'stopped',
  code: 'workbench_disabled',
  message: '工作台未启用',
  components: { ok: true, version: '0.5.0', missing: [] },
};
const ready: WorkbenchStatus = { ...stopped, state: 'ready', code: undefined, message: undefined };
const nativeMatchMedia = window.matchMedia;
const nativeLocation = Object.getOwnPropertyDescriptor(window, 'location');

/** antd 的断点靠 matchMedia：(min-width: 992px) 命中时算宽屏（lg 及以上）。 */
function viewport(wide: boolean) {
  window.matchMedia = ((query: string) => ({
    matches: wide && /min-width:\s*992px/.test(query),
    media: query,
    onchange: null,
    addListener: () => undefined,
    removeListener: () => undefined,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
    dispatchEvent: () => false,
  })) as typeof window.matchMedia;
}

/** jsdom 不实现页面跳转：让 window.location 的 replace 与 assign 变成可观察的替身，地址本身仍是真实的。 */
function stubNavigation() {
  const real = window.location;
  const replace = vi.fn();
  const assign = vi.fn();
  const stub = new Proxy({} as Location, {
    get(_target, prop) {
      if (prop === 'replace') return replace;
      if (prop === 'assign') return assign;
      const value = Reflect.get(real, prop, real);
      return typeof value === 'function' ? value.bind(real) : value;
    },
  });
  Object.defineProperty(window, 'location', { configurable: true, get: () => stub });
  return { replace, assign };
}

/** 当前的地址（不含查询串）。 */
const location = () => window.location.pathname + window.location.search;

function mount(path: string) {
  window.history.replaceState({}, '', path);
  return render(
    <ConfigProvider theme={{ token: { motion: false } }}>
      <AntApp>
        <App />
      </AntApp>
    </ConfigProvider>,
  );
}

const topbar = () => screen.getByTestId('tgw-topbar');

describe('统一顶栏与模式切换', () => {
  beforeEach(() => {
    vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined); // jsdom 没有实现；导航后会滚回页首
    vi.spyOn(api, 'session').mockResolvedValue(session);
    vi.spyOn(api, 'getWorkbench').mockResolvedValue(stopped);
    sessionStorage.clear();
  });

  afterEach(() => {
    vi.useRealTimers();
    window.matchMedia = nativeMatchMedia;
    Object.defineProperty(window, 'location', nativeLocation!);
    sessionStorage.clear();
    vi.restoreAllMocks();
  });

  it('1440：顶栏有品牌与两个模式入口，侧栏只列网关管理的页面', async () => {
    viewport(true);
    mount('/');

    const bar = await screen.findByTestId('tgw-topbar');
    expect(within(bar).getByTestId('tgw-brand')).toHaveTextContent('TGW');
    const gateway = within(bar).getByRole('link', { name: '网关管理' });
    const workbench = within(bar).getByRole('link', { name: '任务工作台' });
    expect(gateway).toHaveAttribute('aria-current', 'page');
    expect(workbench).not.toHaveAttribute('aria-current');
    expect(workbench).toHaveAttribute('href', '/workbench');

    const nav = await screen.findByRole('navigation', { name: '主导航' });
    expect(within(nav).queryByRole('menuitem', { name: '任务工作台' })).toBeNull();
    expect(within(nav).getByRole('menuitem', { name: '总览' })).toBeInTheDocument();
    expect(within(nav).getByRole('menuitem', { name: '项目' })).toBeInTheDocument();
  });

  it('未启用时点顶栏「任务工作台」进看板的启用页，再点「网关管理」回看板', async () => {
    viewport(true);
    mount('/');

    fireEvent.click(await within(await screen.findByTestId('tgw-topbar')).findByRole('link', { name: '任务工作台' }));
    await waitFor(() => expect(location()).toBe('/workbench'));
    expect(await screen.findByText('任务工作台未启用')).toBeInTheDocument();
    expect(within(topbar()).getByRole('link', { name: '任务工作台' })).toHaveAttribute('aria-current', 'page');
    expect(within(topbar()).getByRole('link', { name: '网关管理' })).not.toHaveAttribute('aria-current');

    fireEvent.click(within(topbar()).getByRole('link', { name: '网关管理' }));
    await waitFor(() => expect(location()).toBe('/'));
    expect(screen.getByRole('menuitem', { name: '总览' })).toHaveClass('ant-menu-item-selected');
  });

  it('390：抽屉导航只列网关页面，顶栏的模式切换仍可用', async () => {
    viewport(false);
    mount('/');

    const bar = await screen.findByTestId('tgw-topbar');
    fireEvent.click(within(bar).getByRole('button', { name: '打开导航' }));
    const nav = await screen.findByRole('navigation', { name: '主导航' });
    expect(within(nav).queryByRole('menuitem', { name: '任务工作台' })).toBeNull();
    expect(within(nav).getByRole('menuitem', { name: '项目' })).toBeInTheDocument();

    fireEvent.click(within(bar).getByRole('link', { name: '任务工作台' }));
    await waitFor(() => expect(location()).toBe('/workbench'));
    expect(await screen.findByText('任务工作台未启用')).toBeInTheDocument();

    fireEvent.click(within(topbar()).getByRole('link', { name: '网关管理' }));
    await waitFor(() => expect(location()).toBe('/'));
    fireEvent.click(screen.getByRole('button', { name: '打开导航' }));
    expect(await screen.findByRole('menuitem', { name: '总览' })).toHaveClass('ant-menu-item-selected');
  });

  it('工作台就绪时，顶栏入口直接整页进入工作台界面，并记住来源页面', async () => {
    viewport(true);
    const { assign, replace } = stubNavigation();
    vi.spyOn(api, 'getWorkbench').mockResolvedValue(ready);
    mount('/calls?range=7d');

    const bar = await screen.findByTestId('tgw-topbar');
    await waitFor(() =>
      expect(within(bar).getByRole('link', { name: '任务工作台' })).toHaveAttribute('href', '/workbench/'),
    );
    expect(sessionStorage.getItem(WORKBENCH_RETURN_KEY)).toBe('/calls?range=7d');
    fireEvent.click(within(bar).getByRole('link', { name: '任务工作台' }));
    await waitFor(() => expect(assign).toHaveBeenCalledWith('/workbench/'));
    expect(replace).not.toHaveBeenCalled();
  });

  it('启动中定时重读状态：就绪后顶栏入口直接指向工作台界面', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    viewport(true);
    const get = vi
      .spyOn(api, 'getWorkbench')
      .mockResolvedValueOnce({
        ...stopped,
        state: 'starting',
        code: 'not_ready',
        message: '工作台正在启动',
        enabled: true,
      })
      .mockResolvedValue(ready);
    mount('/');

    const bar = await screen.findByTestId('tgw-topbar');
    const entry = within(bar).getByRole('link', { name: '任务工作台' });
    await waitFor(() => expect(get).toHaveBeenCalledTimes(1));
    expect(entry).toHaveAttribute('href', '/workbench');

    await act(async () => {
      await vi.advanceTimersByTimeAsync(STARTING_POLL_MS);
    });
    await waitFor(() => expect(entry).toHaveAttribute('href', '/workbench/'));
  });

  it('从看板子页面进入工作台后按后退等入口不受影响：侧栏仍可切到其它看板页面', async () => {
    viewport(true);
    mount('/keys');
    expect(await screen.findByRole('menuitem', { name: '对外 Key' })).toHaveClass('ant-menu-item-selected');
    fireEvent.click(screen.getByRole('menuitem', { name: '项目' }));
    await waitFor(() => expect(location()).toBe('/projects'));
    expect(sessionStorage.getItem(WORKBENCH_RETURN_KEY)).toBe('/projects');
  });
});

describe('旧任务地址退役提示（008 T738）', () => {
  beforeEach(() => {
    vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined);
    vi.spyOn(api, 'session').mockResolvedValue(session);
    vi.spyOn(api, 'getWorkbench').mockResolvedValue(stopped);
  });

  afterEach(() => {
    window.matchMedia = nativeMatchMedia;
    Object.defineProperty(window, 'location', nativeLocation!);
    vi.restoreAllMocks();
  });

  it('主导航里不再有旧任务、agent 与工作台入口', async () => {
    viewport(true);
    mount('/');
    const nav = await screen.findByRole('navigation', { name: '主导航' });
    expect(within(nav).queryByRole('menuitem', { name: '任务' })).toBeNull();
    expect(within(nav).queryByRole('menuitem', { name: 'agent' })).toBeNull();
    expect(within(nav).queryByRole('menuitem', { name: '任务工作台' })).toBeNull();
    expect(within(nav).getByRole('menuitem', { name: '项目' })).toBeInTheDocument();
    expect(within(topbar()).getByRole('link', { name: '任务工作台' })).toBeInTheDocument();
  });

  it('/tasks/<旧编号> 只显示退役说明，不读取旧任务、不重定向到工作台', async () => {
    viewport(true);
    const listTasks = vi.spyOn(api, 'listTasks');
    const list = vi.spyOn(api, 'list');
    mount('/tasks/42');
    expect(await screen.findByText('旧任务系统已退役')).toBeInTheDocument();
    expect(screen.getByText(/旧任务编号 42 已不再提供详情/)).toBeInTheDocument();
    expect(location()).toBe('/tasks/42');
    expect(listTasks).not.toHaveBeenCalled();
    expect(list).not.toHaveBeenCalled();
    expect(screen.getByRole('link', { name: '前往任务工作台' })).toHaveAttribute('href', '/workbench');
  });

  it('/agents 也只显示退役说明', async () => {
    viewport(true);
    mount('/agents');
    expect(await screen.findByText('旧任务系统已退役')).toBeInTheDocument();
    expect(location()).toBe('/agents');
  });
});
