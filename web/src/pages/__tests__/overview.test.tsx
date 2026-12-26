import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import { CacheAnalysis } from '../../components/CacheAnalysis';
import { group, issuedKey, overview, upstream } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import Overview from '../Overview';

const GUIDE = '开始使用：接入 agent 之前要完成的步骤';

describe('总览页', () => {
  beforeEach(() => {
    vi.spyOn(api, 'series').mockResolvedValue([]);
    vi.spyOn(api, 'cacheStats').mockResolvedValue([]);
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

  it('自选开始与结束时间精确到分钟，快捷按钮取消选中，清除后回到最近 24 小时', async () => {
    vi.spyOn(api, 'overview').mockResolvedValue(overview());
    vi.spyOn(api, 'listUpstreams').mockResolvedValue([]);
    vi.spyOn(api, 'listKeys').mockResolvedValue([]);
    const from = new Date(2026, 11, 23, 14, 0).getTime();
    const to = new Date(2026, 11, 23, 15, 30).getTime() + 59_999;
    renderWith(`/?from=${from}&to=${to}`, <Overview />);

    expect(await screen.findByRole('link', { name: '查看调用日志' })).toHaveAttribute(
      'href',
      `/calls?from=${from}&to=${to}`,
    );
    expect(screen.getByRole('link', { name: /查看切换/ })).toHaveAttribute(
      'href',
      `/calls?switched=1&from=${from}&to=${to}`,
    );
    expect(screen.getByText('自定义时间段')).toBeInTheDocument();
    expect(api.overview).toHaveBeenCalledWith({ from, to });
    expect(api.series).toHaveBeenCalledWith({ from, to, bucket: 'hour' });

    fireEvent.click(screen.getByRole('button', { name: '清除' }));
    await waitFor(() => expect(screen.queryByText('自定义时间段')).not.toBeInTheDocument());
    expect(screen.getByRole('link', { name: '查看调用日志' })).toHaveAttribute('href', '/calls');
    expect(api.overview).toHaveBeenLastCalledWith(
      expect.objectContaining({ from: expect.any(Number), to: expect.any(Number) }),
    );
  });

  it('自选区间超过 48 小时时趋势按天汇总', async () => {
    vi.spyOn(api, 'overview').mockResolvedValue(overview());
    vi.spyOn(api, 'listUpstreams').mockResolvedValue([]);
    vi.spyOn(api, 'listKeys').mockResolvedValue([]);
    const from = new Date(2026, 11, 20, 0, 0).getTime();
    const to = new Date(2026, 11, 23, 23, 59).getTime() + 59_999;
    renderWith(`/?from=${from}&to=${to}`, <Overview />);
    expect(await screen.findByRole('link', { name: '查看调用日志' })).toHaveAttribute(
      'href',
      `/calls?from=${from}&to=${to}`,
    );
    expect(api.series).toHaveBeenCalledWith({ from, to, bucket: 'day' });
  });

  it('自选参数不完整时回退到最近 24 小时', async () => {
    vi.spyOn(api, 'overview').mockResolvedValue(overview());
    vi.spyOn(api, 'listUpstreams').mockResolvedValue([]);
    vi.spyOn(api, 'listKeys').mockResolvedValue([]);
    renderWith('/?from=1766470000000', <Overview />);
    expect(await screen.findByRole('link', { name: '查看调用日志' })).toHaveAttribute('href', '/calls');
    expect(screen.queryByText('自定义时间段')).not.toBeInTheDocument();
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

it('缓存分析仅按报告量汇总并区分未报告的写入量', async () => {
  vi.spyOn(api, 'overview').mockResolvedValue(overview());
  vi.spyOn(api, 'series').mockResolvedValue([]);
  vi.spyOn(api, 'listUpstreams').mockResolvedValue([]);
  vi.spyOn(api, 'listKeys').mockResolvedValue([]);
  vi.spyOn(api, 'listGroups').mockResolvedValue([]);
  vi.spyOn(api, 'list').mockResolvedValue([]);
  vi.spyOn(api, 'listTasks').mockResolvedValue({ items: [], page: 1, pageSize: 1, total: 0 });
  vi.spyOn(api, 'cacheStats').mockResolvedValue([
    {
      upstreamId: 1,
      upstreamName: '测试上游',
      upstreamModel: 'model-a',
      requests: 2,
      covered: 2,
      hits: 1,
      coveredInput: 1000,
      read: 600,
      written: 0,
      writesReported: 0,
      bound: 1,
      reused: 1,
      changed: 0,
    },
    {
      upstreamId: 1,
      upstreamName: '测试上游',
      upstreamModel: 'model-b',
      requests: 2,
      covered: 1,
      hits: 1,
      coveredInput: 500,
      read: 450,
      written: 0,
      writesReported: 0,
      bound: 2,
      reused: 1,
      changed: 1,
    },
  ]);
  renderWith('/', <Overview />);
  expect(await screen.findByText('model-a')).toBeInTheDocument();
  expect(screen.getByText('70.0%')).toBeInTheDocument();
  expect(screen.getByText('75.0%')).toBeInTheDocument();
  expect(screen.getByText('1.1K')).toBeInTheDocument();
  expect(screen.getByText('450', { selector: '.ant-statistic-content-value' })).toBeInTheDocument();
  expect(screen.getAllByText('未上报')).toHaveLength(3);
  expect(screen.getByText(/共 4 次，3 次上报读取量，0 次上报写入量/)).toBeInTheDocument();
  expect(within(screen.getByRole('row', { name: /model-a/ })).getByText('400')).toBeInTheDocument();
  expect(within(screen.getByRole('row', { name: /model-b/ })).getByText('50')).toBeInTheDocument();
});

it('缓存统计保留已上报的零，未报告读取的请求不参与未命中量', async () => {
  const row = {
    upstreamId: 1,
    upstreamName: '测试上游',
    upstreamModel: 'partial',
    requests: 2,
    covered: 1,
    hits: 1,
    coveredInput: 2_500_000,
    read: 2_000_000,
    written: 0,
    writesReported: 1,
    bound: 0,
    reused: 0,
    changed: 0,
  };
  vi.spyOn(api, 'cacheStats').mockResolvedValue([
    row,
    { ...row, upstreamModel: 'unknown', requests: 1, covered: 0, hits: 0, coveredInput: 0, read: 0, writesReported: 0 },
  ]);
  renderWith('/', <CacheAnalysis groups={[]} rangeOf={() => ({ from: 1, to: 2 })} queryKey="test" />);
  const partial = within(await screen.findByRole('row', { name: /partial/ }));
  expect(partial.getByText('2.00M')).toBeInTheDocument();
  expect(partial.getByText('500K')).toBeInTheDocument();
  expect(partial.queryByText('未上报')).not.toBeInTheDocument();
  expect(screen.getAllByText('500K')).toHaveLength(2);
  expect(screen.getByText('0', { selector: '.ant-statistic-content-value' })).toBeInTheDocument();
  expect(within(screen.getByRole('row', { name: /unknown/ })).getAllByText('未上报')).toHaveLength(3);
  fireEvent.focus(partial.getByText('2.00M'));
  expect(await screen.findByRole('tooltip')).toHaveTextContent('2,000,000 Token');
});

it('读取量大于输入时，不显示负的未命中量，也不用其他成员抵消异常', async () => {
  const row = {
    upstreamId: 1,
    upstreamName: '测试上游',
    upstreamModel: 'invalid',
    requests: 1,
    covered: 1,
    hits: 1,
    coveredInput: 100,
    read: 120,
    written: 1_234_567,
    writesReported: 1,
    bound: 0,
    reused: 0,
    changed: 0,
  };
  vi.spyOn(api, 'cacheStats').mockResolvedValue([
    row,
    { ...row, upstreamModel: 'other', coveredInput: 200, read: 0, hits: 0, written: 0 },
  ]);
  renderWith('/', <CacheAnalysis groups={[]} rangeOf={() => ({ from: 1, to: 2 })} queryKey="invalid" />);
  expect(await screen.findByText('invalid')).toBeInTheDocument();
  expect(screen.queryByText('120.0%')).not.toBeInTheDocument();
  expect(screen.queryByText('-20')).not.toBeInTheDocument();
  expect(screen.queryByText('180')).not.toBeInTheDocument();
  expect(within(screen.getByRole('row', { name: /other/ })).getByText('200')).toBeInTheDocument();
  expect(screen.getAllByText('1.23M')).toHaveLength(2);
});
