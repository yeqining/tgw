import { act, fireEvent, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '../../api';
import type { WorkbenchStatus } from '../../api/types';
import { workbenchCallsLink } from '../../api/workbench';
import { group } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import Workbench, { STARTING_POLL_MS, WORKBENCH_URL, describeComponents, describeIssue } from '../Workbench';

// 008 T707：任务工作台的看板入口。侧车就绪时整页进入工作台；未启用、启动中或不可用时说明情况并给出回到看板的入口。
// 008 T713：未启用时说明费用/数据发送/授权/后台运行并完成首次启用；各状态给修复入口（重试、停用）。

const components = { ok: true, version: '0.5.0', missing: [] };

/** antd 会在两个汉字的按钮文字中间插一个空格（「停用」显示成「停 用」），所以按钮名用正则匹配。 */
const named = (text: string) => new RegExp(`^\\s*${[...text].join('\\s*')}\\s*$`);

function status(over: Partial<WorkbenchStatus> = {}): WorkbenchStatus {
  return { state: 'stopped', components, ...over };
}

/** 推进定时器并等它触发的状态更新渲染完。 */
async function tick() {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(STARTING_POLL_MS);
  });
}

/** 启用页会用到的两个接口：Token 组候选与工作台可用模型（未启用时为空）。 */
function mockLists() {
  vi.spyOn(api, 'listGroups').mockResolvedValue([
    group({ id: 7, modelName: 'coding-standard', note: '' }),
    group({ id: 8, modelName: 'cheap', note: '' }),
  ]);
  vi.spyOn(api, 'getWorkbenchModels').mockResolvedValue({ groups: [] });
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
    mockLists();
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

  it('组件缺失时给出原因与修复办法，并列出缺失的文件', async () => {
    const get = vi
      .spyOn(api, 'getWorkbench')
      .mockResolvedValueOnce(
        status({
          components: {
            ok: false,
            missing: ['openworker-server.exe', 'manifest.json'],
            code: 'component_missing',
            message: '工作台组件缺失：openworker-server.exe',
          },
        }),
      )
      .mockResolvedValue(status({ code: 'workbench_disabled', message: '工作台未启用' }));
    renderWith('/workbench', <Workbench />);

    const warning = await screen.findByText('工作台组件不可用');
    expect(warning.closest('.ant-alert-warning')).not.toBeNull();
    expect(screen.getByText(/请重新安装完整的 TGW.*工作台组件缺失：openworker-server\.exe/)).toBeInTheDocument();
    const missing = screen.getByTestId('missing-components');
    expect(missing).toHaveTextContent('openworker-server.exe');
    expect(missing).toHaveTextContent('manifest.json');
    // 组件不可用时不能启用；补齐组件后可以重新检查状态。
    expect(screen.getByRole('button', { name: '启用任务工作台' })).toBeDisabled();
    fireEvent.click(screen.getByRole('button', { name: '重新检查' }));
    await waitFor(() => expect(get).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(screen.queryByText('工作台组件不可用')).not.toBeInTheDocument());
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
      {
        code: 'not_ready',
        message: '工作台在 1m0s 内没有就绪',
        text: /工作台在 1m0s 内没有就绪/,
      },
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

  it('未启用时说明费用、数据发送、授权与后台运行，选定主组并确认后调用启用', async () => {
    const get = vi
      .spyOn(api, 'getWorkbench')
      .mockResolvedValueOnce(status({ code: 'workbench_disabled', message: '工作台未启用' }))
      .mockResolvedValue(status({ state: 'starting', code: 'not_ready', message: '工作台正在启动', enabled: true }));
    const enable = vi.spyOn(api, 'enableWorkbench').mockResolvedValue({ enabled: true });
    renderWith('/workbench', <Workbench />);

    expect(await screen.findByText('任务工作台未启用')).toBeInTheDocument();
    // 首次启用说明的四项：费用、数据发送、授权、后台运行。
    expect(screen.getByText(/费用：.*TGW 网关转发，按所选 Token 组与阈值计费/)).toBeInTheDocument();
    expect(screen.getByText(/数据发送：.*会发送到所选 Token 组配置的模型上游/)).toBeInTheDocument();
    expect(screen.getByText(/授权：.*创建专属对外 Key/)).toBeInTheDocument();
    expect(screen.getByText(/后台运行：.*停用会停止受理新任务、在途运行安全暂停/)).toBeInTheDocument();

    const submit = screen.getByRole('button', { name: '启用任务工作台' });
    expect(submit).toBeDisabled();

    // 选择主 Token 组（候选来自 GET /api/groups?selectable=true）。
    fireEvent.mouseDown(screen.getByRole('combobox', { name: '选择主 Token 组' }));
    fireEvent.click(await screen.findByTitle('coding-standard'));
    expect(submit).toBeDisabled(); // 还没勾选确认

    fireEvent.click(screen.getByRole('checkbox', { name: '我已了解费用与数据发送' }));
    await waitFor(() => expect(submit).toBeEnabled());
    fireEvent.click(submit);

    await waitFor(() => expect(enable).toHaveBeenCalledWith(7));
    expect(enable).toHaveBeenCalledTimes(1);
    // 启用后进入启动中，并重新读取状态；启动中每 1.5 秒轮询直到就绪。
    expect(await screen.findByText('任务工作台正在启动，就绪后会自动进入。')).toBeInTheDocument();
    await waitFor(() => expect(get.mock.calls.length).toBeGreaterThanOrEqual(2));
    expect(replace).not.toHaveBeenCalled();
  });

  it('启用被接口拒绝（未确认 400）时显示原因，不进入启动中', async () => {
    vi.spyOn(api, 'getWorkbench').mockResolvedValue(status({ code: 'workbench_disabled', message: '工作台未启用' }));
    vi.spyOn(api, 'enableWorkbench').mockRejectedValue(
      new ApiError(400, 'confirm_required', '需要确认：已了解费用与数据发送'),
    );
    renderWith('/workbench', <Workbench />);

    fireEvent.mouseDown(await screen.findByRole('combobox', { name: '选择主 Token 组' }));
    fireEvent.click(await screen.findByTitle('coding-standard'));
    fireEvent.click(screen.getByRole('checkbox', { name: '我已了解费用与数据发送' }));
    const submit = screen.getByRole('button', { name: '启用任务工作台' });
    await waitFor(() => expect(submit).toBeEnabled());
    fireEvent.click(submit);

    expect(await screen.findByText('操作没有成功')).toBeInTheDocument();
    expect(screen.getByText('需要确认：已了解费用与数据发送')).toBeInTheDocument();
    expect(screen.queryByText('任务工作台正在启动，就绪后会自动进入。')).not.toBeInTheDocument();
  });

  it('启动中停用需要二次确认：取消不停用，确认后停止并回到未启用', async () => {
    let disabled = false;
    const get = vi
      .spyOn(api, 'getWorkbench')
      .mockImplementation(async () =>
        disabled
          ? status({ code: 'workbench_disabled', message: '工作台未启用', enabled: false })
          : status({ state: 'starting', code: 'not_ready', message: '工作台正在启动', enabled: true }),
      );
    const disable = vi.spyOn(api, 'disableWorkbench').mockImplementation(async () => {
      disabled = true;
      return { enabled: false };
    });
    renderWith('/workbench', <Workbench />);

    expect(await screen.findByText('任务工作台正在启动，就绪后会自动进入。')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: named('停用') }));
    expect(await screen.findByText('停用任务工作台？')).toBeInTheDocument();
    expect(
      screen.getByText(/停用后将停止受理新任务，在途运行会安全暂停；网关、配置与调用历史仍可用/),
    ).toBeInTheDocument();

    // 取消：什么也不做。
    fireEvent.click(screen.getByRole('button', { name: named('取消') }));
    expect(disable).not.toHaveBeenCalled();

    // 再次点停用并确认。
    fireEvent.click(screen.getByRole('button', { name: named('停用') }));
    await screen.findByText('停用任务工作台？');
    fireEvent.click(screen.getByRole('button', { name: '确认停用' }));
    await waitFor(() => expect(disable).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(get.mock.calls.length).toBeGreaterThanOrEqual(2));
    expect(await screen.findByText('任务工作台未启用')).toBeInTheDocument();
    expect(replace).not.toHaveBeenCalled();
  });

  it('就绪时展示当前组、Key 掩码与可用模型组，同时保留进入工作台的链接', async () => {
    vi.spyOn(api, 'getWorkbench').mockResolvedValue(
      status({
        state: 'ready',
        enabled: true,
        group: { id: 7, name: 'coding-standard' },
        key: { id: 9, mask: 'sk-tgw-…c21e' },
      }),
    );
    vi.spyOn(api, 'getWorkbenchModels').mockResolvedValue({
      groups: [{ id: 7, name: 'coding-standard', models: ['glm-5.4', 'glm-4.6'] }],
    });
    renderWith('/workbench', <Workbench />);

    expect(await screen.findByText('正在进入任务工作台…')).toBeInTheDocument();
    expect(screen.getByText('当前 Token 组：coding-standard（#7）')).toBeInTheDocument();
    expect(screen.getByText('专属 Key：sk-tgw-…c21e')).toBeInTheDocument();
    expect(await screen.findByText(/可用模型组：coding-standard（glm-5\.4、glm-4\.6）/)).toBeInTheDocument();
    expect(screen.getByRole('link', { name: '点这里打开工作台' })).toHaveAttribute('href', '/workbench/');
    expect(screen.getByRole('button', { name: named('停用') })).toBeInTheDocument();
    await waitFor(() => expect(replace).toHaveBeenCalledWith(WORKBENCH_URL));
  });

  it('组件缺失、版本不符、摘要不符与未授权分别说明原因，并可重试', async () => {
    const cases = [
      {
        code: 'component_missing',
        message: '工作台组件缺失：openworker-server.exe',
        componentsOverride: {
          ok: false,
          missing: ['openworker-server.exe'],
          code: 'component_missing',
          message: '工作台组件缺失：openworker-server.exe',
        },
        text: /工作台组件缺失或不完整.*工作台组件缺失：openworker-server\.exe/,
        missing: 'openworker-server.exe',
      },
      {
        code: 'version_mismatch',
        message: '组件版本 0.4.0 与 TGW 0.5.0 不一致',
        componentsOverride: {
          ok: false,
          missing: [],
          code: 'version_mismatch',
          message: '组件版本 0.4.0 与 TGW 0.5.0 不一致',
        },
        text: /版本与这个 TGW 不一致.*组件版本 0\.4\.0 与 TGW 0\.5\.0 不一致/,
      },
      {
        code: 'digest_mismatch',
        message: '摘要不符：openworker-server.exe',
        componentsOverride: {
          ok: false,
          missing: [],
          code: 'digest_mismatch',
          message: '摘要不符：openworker-server.exe',
        },
        text: /可能被替换或损坏.*摘要不符：openworker-server\.exe/,
      },
      {
        code: 'unauthorized',
        message: '工作台专属 Key 未授权',
        componentsOverride: undefined,
        text: /工作台专属 Key 未授权或不可用.*工作台专属 Key 未授权/,
      },
    ];
    for (const c of cases) {
      vi.restoreAllMocks();
      mockLists();
      const get = vi
        .spyOn(api, 'getWorkbench')
        .mockResolvedValueOnce(
          status({
            state: 'error',
            code: c.code,
            message: c.message,
            components: c.componentsOverride ?? components,
          }),
        )
        .mockResolvedValue(status({ code: 'workbench_disabled', message: '工作台未启用' }));
      const retry = vi.spyOn(api, 'retryWorkbench').mockResolvedValue(status());
      const view = renderWith('/workbench', <Workbench />);

      expect(await screen.findByText('任务工作台不可用')).toBeInTheDocument();
      expect(screen.getByText(c.text)).toBeInTheDocument();
      if (c.missing) {
        expect(screen.getByTestId('missing-components')).toHaveTextContent(c.missing);
      }

      fireEvent.click(screen.getByRole('button', { name: /重\s*试/ }));
      await waitFor(() => expect(retry).toHaveBeenCalledTimes(1));
      await waitFor(() => expect(get).toHaveBeenCalledTimes(2));
      expect(await screen.findByText('任务工作台未启用')).toBeInTheDocument();
      view.unmount();
    }
  });

  it('浏览与启用页只读工作台状态与授权组，不产生任何推理请求', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch');
    vi.spyOn(api, 'getWorkbench').mockResolvedValue(status({ code: 'workbench_disabled', message: '工作台未启用' }));
    const enable = vi.spyOn(api, 'enableWorkbench');
    const disable = vi.spyOn(api, 'disableWorkbench');
    const retry = vi.spyOn(api, 'retryWorkbench');
    renderWith('/workbench', <Workbench />);

    expect(await screen.findByText('任务工作台未启用')).toBeInTheDocument();
    await waitFor(() => expect(api.listGroups).toHaveBeenCalledWith({ selectable: true }));
    // 没有向模型端点发请求：所有接口来自被替换的 api 客户端，fetch 根本没有被调用。
    expect(fetchSpy).not.toHaveBeenCalled();
    expect(enable).not.toHaveBeenCalled();
    expect(disable).not.toHaveBeenCalled();
    expect(retry).not.toHaveBeenCalled();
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
    expect(describeIssue({ state: 'error', code: 'not_ready', components })).toBe('工作台启动超时，请点「重试」。');
    expect(describeIssue({ state: 'error', code: 'not_ready', message: '工作台在 1m0s 内没有就绪', components })).toBe(
      '工作台在 1m0s 内没有就绪',
    );
    expect(describeIssue({ state: 'error', code: 'unauthorized', components })).toMatch(/专属 Key 未授权或不可用/);
    expect(describeIssue({ state: 'error', code: 'version_mismatch', message: '版本是 0.4.0', components })).toMatch(
      /版本与这个 TGW 不一致.*版本是 0\.4\.0/,
    );
  });

  it('工作台任务到调用日志的深链带上任务、轮次与会话参数', () => {
    expect(workbenchCallsLink('ow-12', 2)).toBe('/calls?workbenchTask=ow-12&workbenchRound=2');
    expect(workbenchCallsLink('ow-12', 2, 's-abc')).toBe(
      '/calls?workbenchTask=ow-12&workbenchRound=2&workbenchSession=s-abc',
    );
    expect(workbenchCallsLink('ow-12')).toBe('/calls?workbenchTask=ow-12');
    expect(workbenchCallsLink('', undefined, 's-abc')).toBe('/calls?workbenchSession=s-abc');
  });
});
