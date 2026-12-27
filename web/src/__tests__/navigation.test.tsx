import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { App as AntApp, ConfigProvider } from 'antd';
import App from '../App';
import { api } from '../api';
import type { Session, WorkbenchStatus } from '../api/types';

// 008 T707：主导航有「任务工作台」入口，/workbench 是看板里的入口页（带斜杠的 /workbench/ 是工作台界面，另一份文档）。
// 宽屏（1440）用侧栏导航，窄屏（390）用抽屉导航，两种宽度下入口都在、都能进出。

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
  return replace;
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

describe('主导航里的任务工作台入口', () => {
  beforeEach(() => {
    vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined); // jsdom 没有实现；导航后会滚回页首
    vi.spyOn(api, 'session').mockResolvedValue(session);
    vi.spyOn(api, 'getWorkbench').mockResolvedValue(stopped);
  });

  afterEach(() => {
    window.matchMedia = nativeMatchMedia;
    Object.defineProperty(window, 'location', nativeLocation!);
    vi.restoreAllMocks();
  });

  it('1440：侧栏导航里有入口，进入后是未启用页，能回到看板', async () => {
    viewport(true);
    mount('/');

    const nav = await screen.findByRole('navigation', { name: '主导航' });
    const entry = await screen.findByRole('menuitem', { name: '任务工作台' });
    expect(nav).toContainElement(entry);

    fireEvent.click(entry);
    await waitFor(() => expect(location()).toBe('/workbench'));
    expect(await screen.findByText('任务工作台未启用')).toBeInTheDocument();
    expect(entry).toHaveClass('ant-menu-item-selected');

    fireEvent.click(screen.getByRole('button', { name: '返回看板' }));
    await waitFor(() => expect(location()).toBe('/'));
    expect(screen.getByRole('menuitem', { name: '总览' })).toHaveClass('ant-menu-item-selected');
  });

  it('390：抽屉导航里有入口，点击后关上抽屉并进入未启用页，还能再导航回去', async () => {
    viewport(false);
    mount('/');

    await screen.findByRole('button', { name: '打开导航' });
    expect(screen.queryByRole('navigation', { name: '主导航' })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: '打开导航' }));

    fireEvent.click(await screen.findByRole('menuitem', { name: '任务工作台' }));
    await waitFor(() => expect(location()).toBe('/workbench'));
    expect(await screen.findByText('任务工作台未启用')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: '返回看板' }));
    await waitFor(() => expect(location()).toBe('/'));
    fireEvent.click(screen.getByRole('button', { name: '打开导航' }));
    // 回到看板首页后：抽屉导航里高亮的是「总览」，入口仍在。
    expect(await screen.findByRole('menuitem', { name: '总览' })).toHaveClass('ant-menu-item-selected');
    expect(screen.getByRole('menuitem', { name: '任务工作台' })).not.toHaveClass('ant-menu-item-selected');
  });

  it('工作台就绪时，从入口页整页进入工作台界面', async () => {
    viewport(true);
    const replace = stubNavigation();
    vi.spyOn(api, 'getWorkbench').mockResolvedValue({
      ...stopped,
      state: 'ready',
      code: undefined,
      message: undefined,
    });
    mount('/keys');

    fireEvent.click(await screen.findByRole('menuitem', { name: '任务工作台' }));
    await waitFor(() => expect(location()).toBe('/workbench'));
    await waitFor(() => expect(replace).toHaveBeenCalledWith('/workbench/'));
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

  it('主导航里不再有旧任务与 agent 入口', async () => {
    viewport(true);
    mount('/');
    const nav = await screen.findByRole('navigation', { name: '主导航' });
    expect(within(nav).queryByRole('menuitem', { name: '任务' })).toBeNull();
    expect(within(nav).queryByRole('menuitem', { name: 'agent' })).toBeNull();
    expect(within(nav).getByRole('menuitem', { name: '任务工作台' })).toBeInTheDocument();
    expect(within(nav).getByRole('menuitem', { name: '项目' })).toBeInTheDocument();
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
