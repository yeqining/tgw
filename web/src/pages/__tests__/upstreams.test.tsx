import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import { T0, runtime, upstream } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import Upstreams from '../Upstreams';

// antd 会在两个汉字的按钮文字中间插一个空格（「删除」显示成「删 除」），所以按钮名用正则匹配。
const named = (text: string) => new RegExp(`^\\s*${[...text].join('\\s*')}\\s*$`);

describe('上游页', () => {
  beforeEach(() => {
    vi.spyOn(api, 'listUpstreams').mockResolvedValue([upstream()]);
  });

  it('列出协议、订阅制标识、服务状态、下架原因与所属模型', async () => {
    vi.spyOn(api, 'listUpstreams').mockResolvedValue([
      upstream({
        name: '智谱 Coding Plan',
        isSubscription: true,
        groups: [{ id: 7, modelName: 'coding-standard' }],
        runtime: runtime({
          effectiveState: 'ejected',
          reason: 'failure',
          since: T0,
          recoverAt: T0 + 5 * 60_000,
          consecutiveFailures: 3,
          lastRequestAt: T0,
          lastRequestOk: false,
          lastRequestOutcome: 'failure',
          lastErrorHint: 'HTTP 502 Bad Gateway',
        }),
      }),
    ]);

    renderWith('/upstreams', <Upstreams />);

    expect(await screen.findByText('智谱 Coding Plan')).toBeInTheDocument();
    expect(screen.getByText('订阅制')).toBeInTheDocument();
    expect(screen.getByText('下架 · 上游故障')).toBeInTheDocument();
    expect(screen.getByText('HTTP 502 Bad Gateway')).toBeInTheDocument();
    // 「最近请求」按结果类别显示：真实流量把上游打下架后，这里是这次失败而不是更早的检测。
    expect(screen.getByText('失败')).toBeInTheDocument();
    expect(screen.getByRole('columnheader', { name: '最近请求' })).toBeInTheDocument();
    expect(screen.queryByRole('columnheader', { name: '最近探测' })).not.toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'coding-standard' })).toHaveAttribute('href', '/groups/7');
    // 普通故障会自动恢复，不出现「解除标记」。
    expect(screen.queryByRole('button', { name: '解除标记' })).not.toBeInTheDocument();
  });

  it('最近请求显示结果类别：瞬时限流、凭据失效，以及从未请求过', async () => {
    vi.spyOn(api, 'listUpstreams').mockResolvedValue([
      upstream({
        id: 1,
        name: '限流的',
        runtime: runtime({ lastRequestAt: T0, lastRequestOk: false, lastRequestOutcome: 'rate_limited' }),
      }),
      upstream({
        id: 2,
        name: '失效的',
        runtime: runtime({ lastRequestAt: T0, lastRequestOk: false, lastRequestOutcome: 'credential_invalid' }),
      }),
      upstream({ id: 3, name: '没用过', runtime: runtime() }),
    ]);

    renderWith('/upstreams', <Upstreams />);

    expect(await screen.findByText('限流的')).toBeInTheDocument();
    expect(screen.getByText('瞬时限流')).toBeInTheDocument();
    expect(screen.getByText('凭据失效')).toBeInTheDocument();
    const row = screen.getByText('没用过').closest('tr');
    expect(row && within(row).getAllByText('—').length).toBeGreaterThan(0);
  });

  it('凭据失效的上游标记为需要人工处理', async () => {
    vi.spyOn(api, 'listUpstreams').mockResolvedValue([
      upstream({
        runtime: runtime({ effectiveState: 'ejected', reason: 'credential_invalid', needsManual: true, since: T0 }),
      }),
    ]);

    renderWith('/upstreams', <Upstreams />);

    expect(await screen.findByText('下架 · 凭据失效')).toBeInTheDocument();
    expect(screen.getByText('需人工处理')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '解除标记' })).toBeInTheDocument();
  });

  it('人工下架的上游，操作按钮变成「上架」', async () => {
    vi.spyOn(api, 'unpinUpstream').mockResolvedValue(runtime());
    vi.spyOn(api, 'listUpstreams').mockResolvedValue([
      upstream({ runtime: runtime({ effectiveState: 'pinned_off' }) }),
    ]);

    renderWith('/upstreams', <Upstreams />);

    fireEvent.click(await screen.findByRole('button', { name: named('上架') }));
    await waitFor(() => expect(api.unpinUpstream).toHaveBeenCalledWith(1));
  });

  it('协议下拉框只有 OpenAI 与 Anthropic 两项：没有 Responses 协议的上游', async () => {
    // 上游协议的选项由 PROTOCOL_LABEL 的键生成。v0.2 加了 Responses 入站后，它的标签表是单独的一张，
    // 这里守住上游页不会把 responses 列出来。
    renderWith('/upstreams', <Upstreams />);
    fireEvent.click(await screen.findByRole('button', { name: '新增上游' }));

    const dialog = await screen.findByRole('dialog');
    fireEvent.mouseDown(within(dialog).getByLabelText('协议'));
    const options = await screen.findByRole('listbox');
    const items = within(options).getAllByRole('option');
    // antd 的无障碍列表里每个 option 以 value 作文本、把显示名写在 aria-label 上；两者都核对。
    expect(items.map((o) => o.textContent)).toEqual(['openai', 'anthropic']);
    expect(items.map((o) => o.getAttribute('aria-label'))).toEqual(['OpenAI Chat Completions', 'Anthropic Messages']);
    expect(within(options).queryByText(/Responses/)).not.toBeInTheDocument();
  });

  it('新增上游：提交名称、地址、凭据与模型列表', async () => {
    vi.spyOn(api, 'createUpstream').mockResolvedValue(upstream());

    renderWith('/upstreams', <Upstreams />);
    fireEvent.click(await screen.findByRole('button', { name: '新增上游' }));

    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText(/保存后不再显示明文/)).toBeInTheDocument();
    fireEvent.change(within(dialog).getByLabelText('名称'), { target: { value: '  智谱主号 ' } });
    fireEvent.change(within(dialog).getByLabelText('接口地址'), {
      target: { value: 'https://open.bigmodel.cn/api/coding/paas/v4' },
    });
    fireEvent.change(within(dialog).getByLabelText('凭据（API Key）'), { target: { value: 'sk-abc123' } });
    fireEvent.change(within(dialog).getByLabelText('能提供的模型'), { target: { value: 'glm-4.6' } });
    fireEvent.click(await screen.findByTitle('glm-4.6'));
    fireEvent.click(within(dialog).getByRole('button', { name: named('保存') }));

    await waitFor(() =>
      expect(api.createUpstream).toHaveBeenCalledWith(
        expect.objectContaining({
          name: '智谱主号',
          baseUrl: 'https://open.bigmodel.cn/api/coding/paas/v4',
          credential: 'sk-abc123',
          protocol: 'openai',
          models: ['glm-4.6'],
          isSubscription: false,
        }),
      ),
    );
  });

  it('编辑时凭据留空表示不修改，页面上只有掩码', async () => {
    vi.spyOn(api, 'patchUpstream').mockResolvedValue(upstream());

    renderWith('/upstreams', <Upstreams />);
    fireEvent.click(await screen.findByRole('button', { name: named('编辑') }));

    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText(/当前保存的是 sk-…7f3a/)).toBeInTheDocument();
    fireEvent.change(within(dialog).getByLabelText('名称'), { target: { value: '智谱备用' } });
    fireEvent.click(within(dialog).getByRole('button', { name: named('保存') }));

    await waitFor(() => expect(api.patchUpstream).toHaveBeenCalled());
    const [, input] = vi.mocked(api.patchUpstream).mock.calls[0];
    expect(input.name).toBe('智谱备用');
    expect(input.credential).toBeUndefined();
  });

  it('删除前列出受影响的对象，确认后才真正删除', async () => {
    vi.spyOn(api, 'upstreamDeleteImpact').mockResolvedValue({
      groups: [{ id: 7, modelName: 'coding-standard' }],
      keys: [{ id: 3, name: '我的 Claude Code', keyHint: 'sk-tgw-…c21e' }],
    });
    vi.spyOn(api, 'deleteUpstream').mockResolvedValue({ status: 'deleted' });

    renderWith('/upstreams', <Upstreams />);
    fireEvent.click(await screen.findByRole('button', { name: named('删除') }));

    const modal = await screen.findByRole('dialog');
    expect(within(modal).getByText('智谱主号')).toBeInTheDocument();
    expect(within(modal).getByText(/它仍然被下面的对象使用，删除后这些对象会失去对它的访问/)).toBeInTheDocument();
    expect(within(modal).getByText(/Token组：coding-standard/)).toBeInTheDocument();
    expect(within(modal).getByText(/对外 Key：我的 Claude Code（sk-tgw-…c21e）/)).toBeInTheDocument();
    expect(api.deleteUpstream).not.toHaveBeenCalled();
    fireEvent.click(within(modal).getByRole('button', { name: '仍然删除' }));

    await waitFor(() => expect(api.deleteUpstream).toHaveBeenCalledWith(1));
  });
});
