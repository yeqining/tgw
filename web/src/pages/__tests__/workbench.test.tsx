import { act, fireEvent, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import type { WorkbenchStatus } from '../../api/types';
import { renderWith } from '../../test/render';
import Workbench, { STARTING_POLL_MS, WORKBENCH_URL, describeComponents, describeIssue } from '../Workbench';

// 008 T707：任务工作台的看板入口。侧车就绪时整页进入工作台；未启用、启动中或不可用时说明情况并给出回到看板的入口。

const components = { ok: true, version: '0.5.0', missing: [] };

function status(over: Partial<WorkbenchStatus> = {}): WorkbenchStatus {
  return { state: 'stopped', components, ...over };
}

/** 推进定时器并等它触发的状态更新渲染完。 */
async function tick() {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(STARTING_POLL_MS);
  });
}

describe('任务工作台入口页', () => {
  let replace: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    replace = vi.fn();
    // jsdom 不实现页面跳转：把 location 换成可观察的替身。
    Object.defineProperty(window, 'location', {
      value: { ...window.location, replace, assign: vi.fn() },
      configurable: true,
      writable: true,
    });
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('未启用时说明情况，网关不受影响，并能回到看板', async () => {
    vi.spyOn(api, 'getWorkbench').mockResolvedValue(status({ code: 'workbench_disabled', message: '工作台未启用' }));
    renderWith('/workbench', <Workbench />);

    expect(await screen.findByText('任务工作台未启用')).toBeInTheDocument();
    expect(screen.getByText(/工作台启用之前，网关、配置与调用记录照常可用/)).toBeInTheDocument();
    expect(screen.queryByText('工作台组件不可用')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '返回看板' }));
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent(/^\/$/));
    expect(replace).not.toHaveBeenCalled();
  });

  it('组件缺失时给出原因与修复办法', async () => {
    vi.spyOn(api, 'getWorkbench').mockResolvedValue(
      status({
        components: {
          ok: false,
          missing: ['openworker-server.exe'],
          code: 'component_missing',
          message: '工作台组件缺失：openworker-server.exe',
        },
      }),
    );
    renderWith('/workbench', <Workbench />);

    const warning = await screen.findByText('工作台组件不可用');
    expect(warning.closest('.ant-alert-warning')).not.toBeNull();
    expect(screen.getByText(/请重新安装完整的 TGW.*工作台组件缺失：openworker-server\.exe/)).toBeInTheDocument();
  });

  it('启动中定时重读状态，就绪后整页进入工作台', async () => {
    const get = vi
      .spyOn(api, 'getWorkbench')
      .mockResolvedValueOnce(status({ state: 'starting', code: 'not_ready', message: '工作台正在启动' }))
      .mockResolvedValueOnce(status({ state: 'starting', code: 'not_ready', message: '工作台正在启动' }))
      .mockResolvedValue(status({ state: 'ready' }));
    renderWith('/workbench', <Workbench />);

    expect(await screen.findByText('任务工作台正在启动，就绪后会自动进入。')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '返回看板' })).toBeInTheDocument();
    expect(get).toHaveBeenCalledTimes(1);

    await tick(); // 还在启动：继续等，不跳转
    expect(get).toHaveBeenCalledTimes(2);
    expect(screen.getByText('任务工作台正在启动，就绪后会自动进入。')).toBeInTheDocument();
    expect(replace).not.toHaveBeenCalled();

    await tick(); // 就绪：整页进入
    expect(get).toHaveBeenCalledTimes(3);
    await waitFor(() => expect(replace).toHaveBeenCalledWith(WORKBENCH_URL));
  });

  it('就绪时直接整页进入工作台', async () => {
    vi.spyOn(api, 'getWorkbench').mockResolvedValue(status({ state: 'ready' }));
    renderWith('/workbench', <Workbench />);

    expect(await screen.findByText('正在进入任务工作台…')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: '点这里打开工作台' })).toHaveAttribute('href', '/workbench/');
    await waitFor(() => expect(replace).toHaveBeenCalledTimes(1));
    expect(replace).toHaveBeenCalledWith('/workbench/');
    expect(window.location.assign).not.toHaveBeenCalled();
  });

  it('不可用时区分原因：进程退出、状态目录被占、启动失败', async () => {
    const cases = [
      {
        code: 'sidecar_exited',
        message: '工作台进程已退出（退出码 3）',
        text: /工作台进程意外退出了。工作台进程已退出（退出码 3）/,
      },
      {
        code: 'already_running',
        message: '另一个工作台进程正在使用这个状态目录',
        text: /另一个工作台进程正在使用这个工作台的数据目录/,
      },
      { code: 'start_failed', message: '读不到工作台专属 Key：x', text: /工作台没能启动。读不到工作台专属 Key：x/ },
    ];
    for (const c of cases) {
      const spy = vi
        .spyOn(api, 'getWorkbench')
        .mockResolvedValue(status({ state: 'error', code: c.code, message: c.message }));
      const view = renderWith('/workbench', <Workbench />);
      expect(await screen.findByText('任务工作台不可用')).toBeInTheDocument();
      expect(screen.getByText(c.text)).toBeInTheDocument();
      expect(screen.getByRole('button', { name: '返回看板' })).toBeInTheDocument();
      expect(replace).not.toHaveBeenCalled();
      view.unmount();
      spy.mockRestore();
    }
  });

  it('读不到状态时提示并提供重试', async () => {
    const get = vi
      .spyOn(api, 'getWorkbench')
      .mockRejectedValueOnce(new Error('连接被拒绝'))
      .mockResolvedValue(status());
    renderWith('/workbench', <Workbench />);

    expect(await screen.findByText('读不到工作台状态')).toBeInTheDocument();
    expect(screen.getByText('连接被拒绝')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /重\s*试/ }));
    expect(await screen.findByText('任务工作台未启用')).toBeInTheDocument();
    expect(get).toHaveBeenCalledTimes(2);
  });
});

describe('工作台原因的说明文字', () => {
  it('组件核对没通过时各有修复办法', () => {
    expect(describeComponents({ ok: false, missing: [], code: 'component_missing', message: '缺 a' })).toMatch(
      /重新安装完整的 TGW.*缺 a/,
    );
    expect(describeComponents({ ok: false, missing: [], code: 'version_mismatch', message: '版本是 0.4.0' })).toMatch(
      /版本与这个 TGW 不一致.*版本是 0\.4\.0/,
    );
    expect(describeComponents({ ok: false, missing: [], code: 'digest_mismatch', message: '摘要不符' })).toMatch(
      /被替换或损坏.*摘要不符/,
    );
    expect(describeComponents({ ok: false, missing: [], code: 'other' })).toBe('工作台组件不可用。');
    expect(describeComponents({ ok: false, missing: [], code: 'other', message: '别的原因' })).toBe('别的原因');
  });

  it('没有状态码或说明时也有话可说', () => {
    expect(describeIssue({ state: 'error', components })).toBe('工作台当前不可用。');
    expect(describeIssue({ state: 'error', code: 'weird', components })).toBe('工作台当前不可用（weird）。');
    expect(describeIssue({ state: 'error', code: 'weird', message: '具体原因', components })).toBe('具体原因');
    expect(describeIssue({ state: 'starting', code: 'not_ready', message: '多余', components })).toBe(
      '工作台正在启动，还没有就绪。',
    );
  });
});
