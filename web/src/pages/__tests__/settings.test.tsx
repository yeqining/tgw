import { fireEvent, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError, DEFAULT_PROMPT_TEMPLATE } from '../../api';
import { ragIndexState, ragModelConfig, scheduleSettings, settings, systemStorage } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import Settings from '../Settings';

// antd 会在两个汉字的按钮文字中间插一个空格（「恢复」显示成「恢 复」），所以按钮名用正则匹配。
const named = (text: string) => new RegExp(`^\\s*${[...text].join('\\s*')}\\s*$`);

const RISK = /不是本机回环地址/;
const RESTARTED = '已保存。监听地址或端口要在重启 TGW 后才生效，其余设置已立即生效';

describe('设置页', () => {
  beforeEach(() => {
    vi.spyOn(api, 'getSettings').mockResolvedValue(settings());
    vi.spyOn(api, 'putSettings').mockResolvedValue(settings());
    // FR-237 起系统配置的内容并入本页，页面加载时会读取目录、全局知识库及语义检索模型配置。
    vi.spyOn(api, 'getSystemStorage').mockResolvedValue(systemStorage());
    vi.spyOn(api, 'listRAGDocuments').mockResolvedValue({ items: [] });
    vi.spyOn(api, 'getRAGModel').mockResolvedValue(ragModelConfig());
    vi.spyOn(api, 'getRAGIndexState').mockResolvedValue(ragIndexState());
  });

  it('系统配置的内容追加在设置表单下方（FR-237）', async () => {
    renderWith('/settings', <Settings />);

    // 原设置表单在前。
    const cooldown = await screen.findByLabelText('冷却起步时长（秒）');
    expect(screen.getByText('系统设置')).toBeInTheDocument();

    // 原系统配置的四块内容在后，且顺序是目录总览 → 自定义路径 → 缓存清理 → 全局知识库。
    // 「项目临时缓存与附件」在目录总览表格的功能目录列里也有一行，用标题里的「.tmp 总计」精确定位卡片。
    const overview = await screen.findByText('目录总览与磁盘占用');
    const paths = screen.getByText('自定义目录路径');
    const cache = screen.getByText(/^项目临时缓存与附件（\.tmp 总计 .*）$/);
    const rag = screen.getByText('全局本地知识库（.tgw/rag/global）');

    // 按文档顺序比较：靠前的元素 compareDocumentPosition(靠后的) 带 FOLLOWING 位。
    const before = (a: Element, b: Element) => (a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0;
    expect(before(cooldown, overview)).toBe(true);
    expect(before(overview, paths)).toBe(true);
    expect(before(paths, cache)).toBe(true);
    expect(before(cache, rag)).toBe(true);
  });

  it('显示当前进程实际监听的地址与端口（规格 FR-057）', async () => {
    vi.spyOn(api, 'getSettings').mockResolvedValue(settings({ effective: { address: '127.0.0.1', port: 9000 } }));

    renderWith('/settings', <Settings />);

    expect(await screen.findByLabelText('监听地址')).toHaveValue('127.0.0.1');
    expect(screen.getByText(/当前进程实际监听：/)).toHaveTextContent('127.0.0.1:9000');
    expect(screen.queryByText(RISK)).not.toBeInTheDocument();
  });

  it('监听地址由启动参数指定时说明情况，并且不能在设置页修改', async () => {
    vi.spyOn(api, 'getSettings').mockResolvedValue(
      settings({ listenOverridden: true, effective: { address: '127.0.0.1', port: 9000 } }),
    );

    renderWith('/settings', <Settings />);

    expect(await screen.findByText('监听地址由启动参数指定：127.0.0.1:9000')).toBeInTheDocument();
    expect(screen.getByText(/启动 TGW 时设置了环境变量 TGW_LISTEN/)).toBeInTheDocument();
    expect(screen.getByLabelText('监听地址')).toBeDisabled();
    expect(screen.getByLabelText('端口')).toBeDisabled();
    // 启动参数优先，不存在「等待重启生效」。
    expect(screen.queryByText(/等待重启/)).not.toBeInTheDocument();
  });

  it('桌面窗口显示实际监听端口和桌面专用配置说明', async () => {
    vi.spyOn(api, 'getSettings').mockResolvedValue(
      settings({ listenOverridden: true, effective: { address: '127.0.0.1', port: 9000 } }),
    );
    const marker = document.createElement('meta');
    marker.name = 'tgw-desktop';
    marker.content = '1';
    document.head.append(marker);
    try {
      renderWith('/settings', <Settings />);
      expect(await screen.findByText('仅本机可访问 · 127.0.0.1:9000')).toBeInTheDocument();
      expect(screen.getByText(/TGW_DESKTOP_PORT/)).toBeInTheDocument();
      expect(screen.queryByText(/TGW_LISTEN/)).not.toBeInTheDocument();
    } finally {
      marker.remove();
    }
  });

  it('监听地址改成非回环地址时提示风险', async () => {
    renderWith('/settings', <Settings />);

    const address = await screen.findByLabelText('监听地址');
    expect(screen.queryByText(RISK)).not.toBeInTheDocument();

    fireEvent.change(address, { target: { value: '0.0.0.0' } });

    expect(await screen.findByText('监听地址 0.0.0.0 不是本机回环地址')).toBeInTheDocument();
    expect(screen.getByText(/任何能打开看板的程序都可以查看上游配置/)).toBeInTheDocument();
  });

  it('保存时把界面上的秒换算成毫秒，时区与保留期原样提交', async () => {
    renderWith('/settings', <Settings />);

    const cooldown = await screen.findByLabelText('冷却起步时长（秒）');
    // 45000 毫秒在界面上显示成 45 秒。
    expect(cooldown).toHaveValue('45');
    fireEvent.change(cooldown, { target: { value: '90' } });
    fireEvent.change(screen.getByLabelText('巡检间隔（秒）'), { target: { value: '120' } });
    fireEvent.click(screen.getByRole('button', { name: '保存设置' }));

    await waitFor(() =>
      expect(api.putSettings).toHaveBeenCalledWith(
        expect.objectContaining({
          listen: { address: '127.0.0.1', port: 8787 },
          health: expect.objectContaining({ cooldownBaseMs: 90_000, cooldownMaxMs: 600_000, failureThreshold: 3 }),
          probe: { enabled: false, intervalMs: 120_000 },
          timezone: 'Asia/Shanghai',
          logRetentionDays: 30,
        }),
      ),
    );
    expect(await screen.findByText('已保存，立即对新发起的调用生效')).toBeInTheDocument();
  });

  it('监听地址或端口改动后明确反馈需要重启才生效（规格 FR-048）', async () => {
    vi.spyOn(api, 'putSettings').mockResolvedValue(
      settings({ listen: { address: '0.0.0.0', port: 8787 }, restartRequired: true }),
    );

    renderWith('/settings', <Settings />);

    fireEvent.change(await screen.findByLabelText('监听地址'), { target: { value: '0.0.0.0' } });
    fireEvent.click(screen.getByRole('button', { name: '保存设置' }));

    expect(await screen.findByText(RESTARTED)).toBeInTheDocument();
    // 表单按服务端返回的值重新显示，并持续提示等待重启。
    expect(await screen.findByText('监听地址或端口已修改，等待重启')).toBeInTheDocument();
  });

  it('冷却上限小于起步时长时不提交', async () => {
    renderWith('/settings', <Settings />);

    fireEvent.change(await screen.findByLabelText('冷却上限（秒）'), { target: { value: '20' } });
    fireEvent.click(screen.getByRole('button', { name: '保存设置' }));

    // 两个字段互相矛盾，各自都标出原因。整张表单的校验在 jsdom 高并发下较慢，用 waitFor 等它跑完。
    await waitFor(
      () => {
        expect(screen.getAllByText('冷却上限不能小于冷却起步时长')).toHaveLength(2);
      },
      { timeout: 10_000 },
    );
    expect(api.putSettings).not.toHaveBeenCalled();
  });

  it('全部恢复默认值只改表单，保存后才生效', async () => {
    renderWith('/settings', <Settings />);

    expect(await screen.findByLabelText('冷却起步时长（秒）')).toHaveValue('45');
    fireEvent.click(screen.getByRole('button', { name: '全部恢复默认值' }));
    fireEvent.click(await screen.findByRole('button', { name: named('恢复') }));

    // 恢复默认值会一次性重置整张表单的几十个字段。
    await waitFor(() => expect(screen.getByLabelText('冷却起步时长（秒）')).toHaveValue('30'));
    expect(api.putSettings).not.toHaveBeenCalled();
  });

  it('调度分组：分钟与小时换算成毫秒、扫描范围按行拆分、保留 pauseAll（T155）', async () => {
    vi.spyOn(api, 'getSettings').mockResolvedValue(
      settings({
        schedule: scheduleSettings({
          maxConcurrent: 3,
          retryIntervalMs: 1_800_000, // 30 分钟
          quotaWaitMaxMs: 43_200_000, // 12 小时
          lowMaxWaitMs: 3_600_000, // 60 分钟
          workdirExclusive: true,
          scanPaths: ['C:\\bin'],
          pauseAll: true,
        }),
      }),
    );

    renderWith('/settings', <Settings />);

    expect(await screen.findByLabelText('全局并发数')).toHaveValue('3');
    expect(screen.getByLabelText('重试间隔（分钟）')).toHaveValue('30');
    expect(screen.getByLabelText('等待额度上限（小时）')).toHaveValue('12');
    expect(screen.getByLabelText('低优先级最长等待（分钟）')).toHaveValue('60');

    fireEvent.change(screen.getByLabelText('全局并发数'), { target: { value: '2' } });
    fireEvent.change(screen.getByLabelText('重试间隔（分钟）'), { target: { value: '10' } });
    fireEvent.change(screen.getByLabelText('等待额度上限（小时）'), { target: { value: '6' } });
    fireEvent.change(screen.getByLabelText('低优先级最长等待（分钟）'), { target: { value: '0' } });
    fireEvent.change(screen.getByLabelText('扫描范围（每行一个目录）'), {
      target: { value: 'D:\\tools\\bin\n  \nC:\\custom\\bin\n' },
    });
    fireEvent.click(screen.getByRole('button', { name: '保存设置' }));

    await waitFor(() =>
      expect(api.putSettings).toHaveBeenCalledWith(
        expect.objectContaining({
          schedule: expect.objectContaining({
            maxConcurrent: 2,
            retryIntervalMs: 600_000,
            quotaWaitMaxMs: 21_600_000,
            lowMaxWaitMs: 0,
            workdirExclusive: true,
            scanPaths: ['D:\\tools\\bin', 'C:\\custom\\bin'],
            pauseAll: true,
          }),
        }),
      ),
    );
  });

  it('默认提示词模板支持「恢复默认」且不直接提交（T155）', async () => {
    vi.spyOn(api, 'getSettings').mockResolvedValue(
      settings({ schedule: scheduleSettings({ promptTemplate: '自定义模板内容' }) }),
    );

    renderWith('/settings', <Settings />);

    const tpl = await screen.findByLabelText('默认提示词模板');
    expect(tpl).toHaveValue('自定义模板内容');

    fireEvent.click(screen.getByRole('button', { name: '恢复默认模板' }));
    await waitFor(() => expect(tpl).toHaveValue(DEFAULT_PROMPT_TEMPLATE));
    expect(api.putSettings).not.toHaveBeenCalled();
  });

  it('调度设置被服务端拒绝（422 schedule_invalid）时显示服务端返回的错误说明（T155）', async () => {
    vi.spyOn(api, 'putSettings').mockRejectedValue(
      new ApiError(422, 'schedule_invalid', 'schedule.quotaWaitMaxMs 必须 ≥ retryIntervalMs 的 2 倍'),
    );

    renderWith('/settings', <Settings />);

    fireEvent.change(await screen.findByLabelText('等待额度上限（小时）'), { target: { value: '1' } });
    fireEvent.click(screen.getByRole('button', { name: '保存设置' }));

    expect(await screen.findByText('schedule.quotaWaitMaxMs 必须 ≥ retryIntervalMs 的 2 倍')).toBeInTheDocument();
  });
});
