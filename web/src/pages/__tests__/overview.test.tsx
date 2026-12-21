import { fireEvent, screen } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import { group, issuedKey, overview, upstream } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import Overview from '../Overview';

const GUIDE = '开始使用：接入 agent 之前要完成的步骤';

describe('总览页', () => {
  beforeEach(() => {
    vi.spyOn(api, 'series').mockResolvedValue([]);
    vi.spyOn(api, 'listGroups').mockResolvedValue([]);
    vi.spyOn(api, 'list').mockResolvedValue([]);
    vi.spyOn(api, 'listTasks').mockResolvedValue({ items: [], page: 1, pageSize: 1, total: 0 });
  });

  it('没有任何配置时显示接入 agent 之前要完成的步骤', async () => {
    vi.spyOn(api, 'overview').mockResolvedValue(overview());
    vi.spyOn(api, 'listUpstreams').mockResolvedValue([]);
    vi.spyOn(api, 'listKeys').mockResolvedValue([]);

    renderWith('/', <Overview />);

    expect(await screen.findByText(GUIDE)).toBeInTheDocument();
    expect(screen.getByRole('link', { name: '新增上游' })).toHaveAttribute('href', '/upstreams');
    expect(screen.getByRole('link', { name: '创建 Token组并加入成员' })).toHaveAttribute('href', '/groups');
    expect(screen.getByRole('link', { name: '把 agent 指向网关' })).toHaveAttribute('href', '/keys');
  });

  it('只有上游时继续显示引导，分开提供托管与手动接入', async () => {
    vi.spyOn(api, 'overview').mockResolvedValue(overview());
    vi.spyOn(api, 'listUpstreams').mockResolvedValue([upstream()]);
    vi.spyOn(api, 'listKeys').mockResolvedValue([]);
    renderWith('/', <Overview />);
    expect(await screen.findByText('已配置 1 / 3')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: '扫描并启用本机 agent' })).toHaveAttribute('href', '/agents');
    expect(screen.getByRole('link', { name: '创建对外 Key' })).toHaveAttribute('href', '/keys');
  });

  it('总览按选择的时间进入日志，待办使用独立筛选', async () => {
    vi.spyOn(api, 'overview').mockResolvedValue(overview());
    vi.spyOn(api, 'listUpstreams').mockResolvedValue([]);
    vi.spyOn(api, 'listKeys').mockResolvedValue([]);
    renderWith('/?range=7d', <Overview />);
    expect(await screen.findByRole('link', { name: '查看调用日志' })).toHaveAttribute('href', '/calls?range=7d');
    expect(screen.getByRole('link', { name: /待我确认/ })).toHaveAttribute('href', '/tasks?acceptance=reviewing');
    expect(screen.getByRole('link', { name: /查看切换/ })).toHaveAttribute('href', '/calls?switched=1&range=7d');
  });

  it('已有配置时不再显示引导，改为展示总体指标与各模型的调用情况', async () => {
    vi.spyOn(api, 'overview').mockResolvedValue(
      overview({
        totals: {
          requests: 12,
          success: 10,
          failed: 2,
          unavailable: 0,
          rejectedAuth: 3,
          rejectedThreshold: 1,
          cancelled: 0,
          switched: 2,
          inputTokens: 1234,
          outputTokens: 567,
        },
        upstreams: { serving: 2, partial: 0, ejected: 1, pinnedOff: 0, needsManual: 0 },
        models: [
          {
            groupId: 7,
            modelName: 'coding-standard',
            requests: 12,
            success: 10,
            failed: 2,
            switched: 2,
            inputTokens: 1234,
            outputTokens: 567,
          },
          {
            groupId: 0,
            modelName: '',
            requests: 1,
            success: 0,
            failed: 0,
            switched: 0,
            inputTokens: 0,
            outputTokens: 0,
          },
        ],
        upstreamStats: [
          {
            upstreamId: 1,
            upstreamName: '智谱主号',
            requests: 14,
            success: 10,
            failed: 4,
            avgDurationMs: 1250,
            inputTokens: 1234,
            outputTokens: 567,
          },
        ],
      }),
    );
    vi.spyOn(api, 'listUpstreams').mockResolvedValue([upstream()]);
    vi.spyOn(api, 'listKeys').mockResolvedValue([issuedKey()]);
    vi.mocked(api.listGroups).mockResolvedValue([group()]);
    renderWith('/', <Overview />);
    expect(await screen.findByRole('link', { name: 'coding-standard' })).toHaveAttribute('href', '/groups/7');
    expect(screen.queryByText(GUIDE)).not.toBeInTheDocument();
    fireEvent.click(await screen.findByText('查看接入指引'));
    expect(screen.getByText(GUIDE)).toBeInTheDocument();
    // 空 modelName 兜底显示为 (未指定模型)，不显示空白。
    expect(screen.getByText('(未指定模型)')).toBeInTheDocument();
    // 成功率 = 10 / (10 + 2)。
    expect(screen.getAllByText('83.3%').length).toBeGreaterThan(0);
    // token 用量在卡片与表格里都有：1234 → 1.2K，567 → 567。
    expect(screen.getAllByText('1.2K / 567').length).toBeGreaterThan(0);
    expect(screen.getByRole('link', { name: '查看调用日志' })).toHaveAttribute('href', '/calls');

    // 按上游的调用情况：名称跳到按上游筛选的调用日志，展示成功率与平均耗时。
    expect(screen.getByText('按上游的调用情况')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: '智谱主号' })).toHaveAttribute('href', '/calls?upstreamId=1');
    expect(screen.getByRole('link', { name: '管理上游' })).toHaveAttribute('href', '/upstreams');
    expect(screen.getByText('71.4%')).toBeInTheDocument();
    expect(screen.getByText('1.25 秒')).toBeInTheDocument();
  });

  it('需要人工处理的上游有醒目提示', async () => {
    vi.spyOn(api, 'overview').mockResolvedValue(overview({ needsManual: [{ id: 1, name: '智谱主号' }] }));
    vi.spyOn(api, 'listUpstreams').mockResolvedValue([upstream()]);
    vi.spyOn(api, 'listKeys').mockResolvedValue([]);

    renderWith('/', <Overview />);

    expect(await screen.findByText('有上游需要人工处理')).toBeInTheDocument();
    expect(screen.getByText('智谱主号')).toBeInTheDocument();
    expect(screen.getByText(/不会自动恢复/)).toBeInTheDocument();
  });

  it('读取失败时说明原因，而不是显示成「没有数据」', async () => {
    vi.spyOn(api, 'overview').mockRejectedValue(new Error('无法连接网关，请确认 TGW 正在运行'));
    vi.spyOn(api, 'listUpstreams').mockResolvedValue([upstream()]);
    vi.spyOn(api, 'listKeys').mockResolvedValue([]);

    renderWith('/', <Overview />);

    expect(await screen.findByText('无法读取总览')).toBeInTheDocument();
    expect(screen.getByText('无法连接网关，请确认 TGW 正在运行')).toBeInTheDocument();
  });
});
