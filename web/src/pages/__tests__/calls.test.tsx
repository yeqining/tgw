import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import { call } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import Calls from '../Calls';

const DAY = 86_400_000;

describe('调用日志页', () => {
  beforeEach(() => {
    vi.spyOn(api, 'listKeys').mockResolvedValue([]);
    vi.spyOn(api, 'listGroups').mockResolvedValue([]);
    vi.spyOn(api, 'listUpstreams').mockResolvedValue([]);
  });

  it('每条记录直接显示入站协议、是否转换、是否切换与每次尝试的成员、结果与耗时', async () => {
    vi.spyOn(api, 'listCalls').mockResolvedValue({ items: [call()], total: 1, page: 1, pageSize: 20 });

    renderWith('/calls', <Calls />);

    expect(await screen.findByText('req_01HZX8K3V7')).toBeInTheDocument();
    expect(screen.getByText('切换过')).toBeInTheDocument();
    expect(screen.getByText('转换')).toBeInTheDocument();
    expect(screen.getByText('智谱主号')).toBeInTheDocument();
    expect(screen.getByText('MiniMax 备用')).toBeInTheDocument();
    expect(screen.getByText('HTTP 500 · 500 毫秒')).toBeInTheDocument();
    expect(screen.getByText('失败')).toBeInTheDocument();
    expect(screen.getAllByText('成功')).toHaveLength(2);
    expect(screen.getByText('10 / 20')).toBeInTheDocument();
    // 每次尝试带上游模型与错误摘要（2026-12-23：调用日志要能看出具体是哪个上游模型失败）。
    expect(screen.getByText('glm-5.4')).toBeInTheDocument();
    expect(screen.getByText('MiniMax-M4')).toBeInTheDocument();
    expect(screen.getByText('上游返回 500')).toBeInTheDocument();
  });

  it('调用与每次尝试分别计算缓存未命中量，写入零和未上报分开显示', async () => {
    const sample = call({
      routingStrategy: 'cache',
      routingReason: 'session',
      inputTokens: 2_500_000,
      cacheReadTokens: 2_000_000,
      cacheWriteTokens: null,
    });
    const [first, last] = sample.attempts!;
    sample.attempts = [
      { ...first, inputTokens: 4, cacheReadTokens: 8, cacheWriteTokens: 0 },
      { ...last, inputTokens: 2_500_000, cacheReadTokens: 2_000_000, cacheWriteTokens: null },
    ];
    vi.spyOn(api, 'listCalls').mockResolvedValue({ items: [sample], total: 1, page: 1, pageSize: 20 });
    vi.spyOn(api, 'getCall').mockResolvedValue(sample);
    renderWith('/calls', <Calls />);
    const pair = await screen.findByText('2.50M / 20');
    fireEvent.mouseEnter(pair);
    expect(await screen.findByRole('tooltip')).toHaveTextContent('输入 2,500,000 / 输出 20 Token');
    fireEvent.mouseLeave(pair);
    fireEvent.click(screen.getByText(sample.requestId));
    const drawer = within(await screen.findByRole('dialog'));
    expect(await drawer.findByText(/^读取 .*未命中/)).toHaveTextContent('读取 2.00M · 未命中 500K · 写入 未上报');
    expect(drawer.getByRole('row', { name: /智谱主号/ })).toHaveTextContent('8 · — · 0');
    expect(drawer.getByRole('row', { name: /MiniMax 备用/ })).toHaveTextContent('2.00M · 500K · 未上报');
  });

  it('无对外 Key 的 SPEC 调用显示看板来源', async () => {
    vi.spyOn(api, 'listCalls').mockResolvedValue({
      items: [call({ keyId: null, keyName: '看板 · SPEC 辅助编写' })],
      total: 1,
      page: 1,
      pageSize: 20,
    });
    renderWith('/calls', <Calls />);
    expect(await screen.findByText('看板 · SPEC 辅助编写')).toBeInTheDocument();
  });

  it('探测记录单独标明，不属于任何 Key', async () => {
    vi.spyOn(api, 'listCalls').mockResolvedValue({
      items: [call({ isProbe: true, keyId: null, keyName: '', switched: false, converted: false })],
      total: 1,
      page: 1,
      pageSize: 20,
    });

    renderWith('/calls', <Calls />);

    expect(await screen.findByText('req_01HZX8K3V7')).toBeInTheDocument();
    expect(screen.getAllByText('探测').length).toBeGreaterThanOrEqual(2);
  });

  it('Responses 入站的调用显示「OpenAI Responses」，并标明经过了协议转换', async () => {
    // v0.2 的 /v1/responses 入站端点：每次调用都经协议转换（没有 Responses 协议的上游）。
    vi.spyOn(api, 'listCalls').mockResolvedValue({
      items: [call({ inboundProtocol: 'responses' })],
      total: 1,
      page: 1,
      pageSize: 20,
    });
    vi.spyOn(api, 'getCall').mockResolvedValue(call({ inboundProtocol: 'responses' }));

    renderWith('/calls', <Calls />);

    expect(await screen.findByText('req_01HZX8K3V7')).toBeInTheDocument();
    // 列表里用简称：Responses 与 Chat Completions 都是 OpenAI 的协议，只写「OpenAI」分不清。
    expect(screen.getByText('OpenAI Responses')).toBeInTheDocument();
    expect(screen.getByText('转换')).toBeInTheDocument();
    expect(screen.queryByText('OpenAI')).not.toBeInTheDocument();

    fireEvent.click(screen.getByText('req_01HZX8K3V7'));
    const dialog = await screen.findByRole('dialog');
    expect(await within(dialog).findByText('OpenAI Responses')).toBeInTheDocument();
    expect(within(dialog).getByText('经过协议转换')).toBeInTheDocument();
  });

  it('被阈值拒绝的请求没有发起尝试，如实说明', async () => {
    vi.spyOn(api, 'listCalls').mockResolvedValue({
      items: [
        call({
          outcome: 'rejected_threshold',
          httpStatus: 429,
          errorCode: 'threshold_reached',
          switched: false,
          converted: false,
          attempts: [],
          charges: [],
        }),
      ],
      total: 1,
      page: 1,
      pageSize: 20,
    });

    renderWith('/calls', <Calls />);

    expect(await screen.findByText('阈值拒绝')).toBeInTheDocument();
    expect(screen.getByText('threshold_reached')).toBeInTheDocument();
    expect(screen.getByText('没有发起尝试（请求在网关内被拒绝或取消）')).toBeInTheDocument();
  });

  it('从任务执行查看全部时间的调用，执行编号可以单独清除', async () => {
    vi.spyOn(api, 'listCalls').mockResolvedValue({ items: [], total: 0, page: 1, pageSize: 20 });
    renderWith('/calls?taskRunId=run-42&keyId=3&range=all', <Calls />);
    expect(await screen.findByText('执行编号 run-42')).toBeInTheDocument();
    expect(api.listCalls).toHaveBeenCalledWith(
      expect.objectContaining({ taskRunId: 'run-42', from: undefined, keyId: 3 }),
    );
    fireEvent.click(screen.getByText('执行编号 run-42').querySelector('.ant-tag-close-icon')!);
    await waitFor(() =>
      expect(api.listCalls).toHaveBeenLastCalledWith(
        expect.objectContaining({ taskRunId: undefined, from: undefined, keyId: 3 }),
      ),
    );
  });

  it('地址栏里的自定义起止时间原样传给接口，关闭时间标签回到最近 24 小时', async () => {
    vi.spyOn(api, 'listCalls').mockResolvedValue({ items: [], total: 0, page: 1, pageSize: 20 });
    const from = new Date(2026, 11, 23, 14, 0).getTime();
    const to = new Date(2026, 11, 23, 14, 30).getTime() + 59_999;
    renderWith(`/calls?from=${from}&to=${to}&keyId=3`, <Calls />);

    const tag = await screen.findByText('时间 2026-12-23 14:00 至 2026-12-23 14:30');
    expect(api.listCalls).toHaveBeenCalledWith(expect.objectContaining({ from, to, keyId: 3 }));
    expect(screen.getByText('自定义时间段')).toBeInTheDocument();

    const before = Date.now();
    fireEvent.click(tag.querySelector('.ant-tag-close-icon')!);
    await waitFor(() =>
      expect(api.listCalls).toHaveBeenLastCalledWith(
        expect.objectContaining({ keyId: 3, to: undefined, from: expect.any(Number) }),
      ),
    );
    const last = vi.mocked(api.listCalls).mock.calls.at(-1)![0];
    expect(last!.from!).toBeGreaterThanOrEqual(before - 86_400_000);
    expect(screen.queryByText('自定义时间段')).not.toBeInTheDocument();
  });

  it('筛选条件来自地址栏并原样传给接口', async () => {
    vi.spyOn(api, 'listCalls').mockResolvedValue({ items: [], total: 0, page: 1, pageSize: 20 });

    const before = Date.now();
    renderWith('/calls?keyId=3&outcome=failed&switched=1&probe=exclude&range=7d', <Calls />);

    await waitFor(() =>
      expect(api.listCalls).toHaveBeenCalledWith(
        expect.objectContaining({ keyId: 3, outcome: 'failed', switched: true, probe: false, page: 1, pageSize: 20 }),
      ),
    );
    // 「最近 7 天」的起点 = 读取那一刻往前推 7 天。
    const from = vi.mocked(api.listCalls).mock.calls[0][0]?.from ?? 0;
    expect(from).toBeGreaterThanOrEqual(before - DAY * 7);
    expect(from).toBeLessThanOrEqual(Date.now() - DAY * 7);
  });

  it('按工作台任务、轮次与会话筛选，列表与详情显示归属（URL 可复现）', async () => {
    const sample = call({ workbenchTask: 'ow-12', workbenchRound: '2', workbenchSession: 's-abc' });
    vi.spyOn(api, 'listCalls').mockResolvedValue({ items: [sample], total: 1, page: 1, pageSize: 20 });
    vi.spyOn(api, 'getCall').mockResolvedValue(sample);
    renderWith('/calls?workbenchTask=ow-12&workbenchRound=2&workbenchSession=s-abc', <Calls />);

    expect(await screen.findByText('req_01HZX8K3V7')).toBeInTheDocument();
    await waitFor(() =>
      expect(api.listCalls).toHaveBeenCalledWith(
        expect.objectContaining({ workbenchTask: 'ow-12', workbenchRound: 2, workbenchSession: 's-abc' }),
      ),
    );
    // 筛选栏里带可清除的标签，输入框也回填当前条件。
    expect(screen.getByText('工作台任务 ow-12')).toBeInTheDocument();
    expect(screen.getByText('工作台轮次 2')).toBeInTheDocument();
    expect(screen.getByText('工作台会话 s-abc')).toBeInTheDocument();
    expect(screen.getByLabelText('工作台任务')).toHaveValue('ow-12');
    expect(screen.getByLabelText('工作台轮次')).toHaveValue('2');
    expect(screen.getByLabelText('工作台会话')).toHaveValue('s-abc');

    // 列表的归属列显示任务号、轮次与会话号。
    const row = screen.getByText('ow-12').closest('tr')!;
    expect(within(row).getByText(/第 2 轮/)).toBeInTheDocument();
    expect(within(row).getByText('s-abc')).toBeInTheDocument();

    // 详情抽屉也显示工作台归属。
    fireEvent.click(screen.getByText(sample.requestId));
    const dialog = await screen.findByRole('dialog');
    expect(await within(dialog).findByText('工作台归属')).toBeInTheDocument();
    expect(within(dialog).getByText('轮次 2')).toBeInTheDocument();
    expect(within(dialog).getByText('ow-12')).toBeInTheDocument();
    expect(within(dialog).getByText('s-abc')).toBeInTheDocument();
  });

  it('工作台筛选输入写入地址栏，可逐个清除或全部清除', async () => {
    vi.spyOn(api, 'listCalls').mockResolvedValue({ items: [], total: 0, page: 1, pageSize: 20 });
    renderWith('/calls', <Calls />);
    expect(await screen.findByText('没有符合条件的调用')).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText('工作台任务'), { target: { value: 'ow-9' } });
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent('workbenchTask=ow-9'));
    expect(await screen.findByText('工作台任务 ow-9')).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText('工作台轮次'), { target: { value: '3' } });
    await waitFor(() =>
      expect(api.listCalls).toHaveBeenLastCalledWith(
        expect.objectContaining({ workbenchTask: 'ow-9', workbenchRound: 3 }),
      ),
    );

    fireEvent.change(screen.getByLabelText('工作台会话'), { target: { value: 's-xyz' } });
    await waitFor(() =>
      expect(api.listCalls).toHaveBeenLastCalledWith(
        expect.objectContaining({ workbenchTask: 'ow-9', workbenchRound: 3, workbenchSession: 's-xyz' }),
      ),
    );
    expect(screen.getByTestId('location')).toHaveTextContent('workbenchSession=s-xyz');
    expect(screen.getByText(/筛选条件保存在地址栏里/)).toBeInTheDocument();

    // 关闭「工作台任务」标签：只清这一项，其余条件保留。
    fireEvent.click(screen.getByText('工作台任务 ow-9').querySelector('.ant-tag-close-icon')!);
    await waitFor(() =>
      expect(api.listCalls).toHaveBeenLastCalledWith(
        expect.objectContaining({ workbenchTask: undefined, workbenchRound: 3, workbenchSession: 's-xyz' }),
      ),
    );
    expect(screen.getByTestId('location')).not.toHaveTextContent('workbenchTask');

    // 清除全部筛选：所有条件都从地址栏里去掉。
    fireEvent.click(screen.getByRole('button', { name: '清除筛选' }));
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent(/^\/calls$/));
    expect(api.listCalls).toHaveBeenLastCalledWith(
      expect.objectContaining({ workbenchTask: undefined, workbenchRound: undefined, workbenchSession: undefined }),
    );
  });

  it('非法的轮次输入不发给接口，任务号筛选仍生效', async () => {
    vi.spyOn(api, 'listCalls').mockResolvedValue({ items: [], total: 0, page: 1, pageSize: 20 });
    renderWith('/calls?workbenchTask=ow-5&workbenchRound=abc', <Calls />);
    await screen.findByText('没有符合条件的调用');
    expect(api.listCalls).toHaveBeenCalledWith(
      expect.objectContaining({ workbenchTask: 'ow-5', workbenchRound: undefined }),
    );
  });

  it('点开一行可以看到每次尝试与阈值扣减的明细', async () => {
    vi.spyOn(api, 'listCalls').mockResolvedValue({ items: [call()], total: 1, page: 1, pageSize: 20 });
    vi.spyOn(api, 'getCall').mockResolvedValue(call());

    renderWith('/calls', <Calls />);
    fireEvent.click(await screen.findByText('req_01HZX8K3V7'));

    await waitFor(() => expect(api.getCall).toHaveBeenCalledWith('req_01HZX8K3V7'));
    const dialog = await screen.findByRole('dialog');
    expect(await within(dialog).findByText('每 5 小时 100 次')).toBeInTheDocument();
    expect(within(dialog).getByText('经过协议转换')).toBeInTheDocument();
    expect(within(dialog).getByText('切换过其他成员')).toBeInTheDocument();
    expect(within(dialog).getByText('未退还')).toBeInTheDocument();
    expect(within(dialog).getByText(/不保存请求与响应的正文/)).toBeInTheDocument();
  });
});
