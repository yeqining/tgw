import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import { T0, modelRuntime, runtime, upstream } from '../../test/fixtures';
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
    // 模型可以手输：上游没公开模型列表、或想要的型号不在列表里时仍然能填。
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

  it('新增上游：点「读取模型」用表单里的地址、协议与凭据读取上游的模型列表，再从中选择', async () => {
    vi.spyOn(api, 'fetchUpstreamModels').mockResolvedValue({ models: ['glm-4.5-air', 'glm-4.6'] });
    vi.spyOn(api, 'createUpstream').mockResolvedValue(upstream());

    renderWith('/upstreams', <Upstreams />);
    fireEvent.click(await screen.findByRole('button', { name: '新增上游' }));

    const dialog = await screen.findByRole('dialog');
    fireEvent.change(within(dialog).getByLabelText('名称'), { target: { value: '智谱主号' } });
    fireEvent.change(within(dialog).getByLabelText('接口地址'), {
      target: { value: 'https://open.bigmodel.cn/api/paas/v4' },
    });
    fireEvent.change(within(dialog).getByLabelText('凭据（API Key）'), { target: { value: 'sk-abc123' } });
    fireEvent.click(within(dialog).getByRole('button', { name: named('读取模型') }));

    await waitFor(() =>
      expect(api.fetchUpstreamModels).toHaveBeenCalledWith({
        baseUrl: 'https://open.bigmodel.cn/api/paas/v4',
        protocol: 'openai',
        credential: 'sk-abc123',
      }),
    );
    expect(await within(dialog).findByText('已读取到 2 个模型')).toBeInTheDocument();

    // 读取到的模型出现在下拉里，点一下即选中，不需要逐个输入。
    // 与对外 Key 页的用例同一手法：下拉项带 title，按 title 取可见面板里的那一项
    // （role=listbox 取到的是 0×0 的无障碍隐藏列表，点它不会选中）。
    fireEvent.mouseDown(within(dialog).getByLabelText('能提供的模型'));
    fireEvent.click(await screen.findByTitle('glm-4.5-air'));
    expect(within(dialog).getByText('glm-4.5-air')).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole('button', { name: named('保存') }));

    await waitFor(() =>
      expect(api.createUpstream).toHaveBeenCalledWith(expect.objectContaining({ models: ['glm-4.5-air'] })),
    );
  });

  it('读取模型失败时在表单里说明原因，不清空已填的内容', async () => {
    vi.spyOn(api, 'fetchUpstreamModels').mockRejectedValue(
      new Error('上游返回了 HTTP 401，没有给出模型列表；请检查接口地址、协议与 API Key'),
    );

    renderWith('/upstreams', <Upstreams />);
    fireEvent.click(await screen.findByRole('button', { name: '新增上游' }));

    const dialog = await screen.findByRole('dialog');
    fireEvent.change(within(dialog).getByLabelText('接口地址'), { target: { value: 'https://example.com' } });
    fireEvent.change(within(dialog).getByLabelText('凭据（API Key）'), { target: { value: 'sk-abc123' } });
    fireEvent.change(within(dialog).getByLabelText('能提供的模型'), { target: { value: '手填的模型' } });
    fireEvent.click(await screen.findByTitle('手填的模型'));
    fireEvent.click(within(dialog).getByRole('button', { name: named('读取模型') }));

    expect(await within(dialog).findByText(/HTTP 401/)).toBeInTheDocument();
    // 弹窗仍然开着，之前填好的模型还在。
    expect(screen.getByRole('dialog')).toBeInTheDocument();
    expect(within(dialog).getByText('手填的模型')).toBeInTheDocument();
  });

  it('新增上游时凭据还没填就点「读取模型」：提示先填 API Key，不发请求', async () => {
    const fetchSpy = vi.spyOn(api, 'fetchUpstreamModels');

    renderWith('/upstreams', <Upstreams />);
    fireEvent.click(await screen.findByRole('button', { name: '新增上游' }));

    const dialog = await screen.findByRole('dialog');
    fireEvent.change(within(dialog).getByLabelText('接口地址'), { target: { value: 'https://example.com' } });
    fireEvent.click(within(dialog).getByRole('button', { name: named('读取模型') }));

    expect(await within(dialog).findByText('请先填写上游的 API Key')).toBeInTheDocument();
    expect(fetchSpy).not.toHaveBeenCalled();
  });

  it('编辑上游：读取模型时带上上游编号，凭据留空则由后端使用已保存的', async () => {
    vi.spyOn(api, 'fetchUpstreamModels').mockResolvedValue({ models: ['glm-4.6', 'glm-4-plus'] });
    const existing = upstream({ models: ['glm-4.6'] });

    renderWith('/upstreams', <Upstreams />);
    fireEvent.click(await screen.findByRole('button', { name: named('编辑') }));

    const dialog = await screen.findByRole('dialog');
    fireEvent.click(within(dialog).getByRole('button', { name: named('读取模型') }));

    await waitFor(() =>
      expect(api.fetchUpstreamModels).toHaveBeenCalledWith({
        upstreamId: existing.id,
        baseUrl: existing.baseUrl,
        protocol: existing.protocol,
      }),
    );
    // 读取到的模型与已保存的合并，都在下拉里。glm-4.6 本来就已选中，
    // 所以页面上有已选的标签和下拉里的项两个同名节点。
    fireEvent.mouseDown(within(dialog).getByLabelText('能提供的模型'));
    expect(await screen.findByTitle('glm-4-plus')).toBeInTheDocument();
    expect(screen.getAllByTitle('glm-4.6').length).toBeGreaterThanOrEqual(2);
  });

  it('表单弹窗不会因为点击遮罩或按 Esc 而关闭', async () => {
    renderWith('/upstreams', <Upstreams />);
    fireEvent.click(await screen.findByRole('button', { name: '新增上游' }));

    const dialog = await screen.findByRole('dialog');
    fireEvent.change(within(dialog).getByLabelText('名称'), { target: { value: '填了一半的名字' } });
    // 点遮罩：弹窗的父节点就是遮罩。
    fireEvent.click(dialog.parentElement ?? dialog);
    // 按 Esc。
    fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape', code: 'Escape' });

    expect(screen.getByRole('dialog')).toBeInTheDocument();
    expect(within(screen.getByRole('dialog')).getByLabelText('名称')).toHaveValue('填了一半的名字');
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

  // 健康判定按「上游 + 模型」进行（规格 FR-013、FR-042）：下面的时间都相对当前时刻，
  // 因为「约 N 分钟」这类文字是相对页面上的现在算的。
  it('部分可用：一个模型因配额耗尽下架，另一个照常在架；逐个模型给出原因与时间', async () => {
    const now = Date.now();
    vi.spyOn(api, 'listUpstreams').mockResolvedValue([
      upstream({
        name: '中转站',
        models: ['glm-5.4', 'MiniMax-M4'],
        runtime: runtime({
          effectiveState: 'partial',
          since: now - 60_000,
          recoverAt: now + 2 * 3_600_000,
          models: [
            modelRuntime({
              model: 'glm-5.4',
              effectiveState: 'ejected',
              reason: 'quota_exhausted',
              since: now - 60_000,
              recoverAt: now + 2 * 3_600_000,
              nextTrialAt: now + 10 * 60_000,
              lastErrorHint: 'MiniMax 套餐额度用完',
            }),
            modelRuntime({ model: 'MiniMax-M4' }),
          ],
        }),
      }),
    ]);

    renderWith('/upstreams', <Upstreams />);

    expect(await screen.findByText('中转站')).toBeInTheDocument();
    expect(screen.getByText('部分可用')).toBeInTheDocument();
    expect(screen.queryByText(/下架 · /)).not.toBeInTheDocument();
    // 状态下面标出不可用的模型与它的原因；在架的模型不标。
    const glm = screen.getByText('glm-5.4');
    expect(glm.nextElementSibling).toHaveTextContent('配额耗尽');
    // 原因与恢复：开始时间、下一次试探、上游给出的重置时间。
    // 耗时的文字按渲染时刻计算，差几毫秒时秒数会进位或借位，所以不核对具体的分秒。
    expect(screen.getByText(/^自 .*约 .*分 .*秒开始试探；上游给出的重置时间 /)).toBeInTheDocument();
    expect(screen.getByText('MiniMax 套餐额度用完')).toBeInTheDocument();
  });

  it('模型全部下架时上游显示下架，逐个模型列出各自的原因', async () => {
    vi.spyOn(api, 'listUpstreams').mockResolvedValue([
      upstream({
        name: '全挂',
        models: ['a', 'b'],
        runtime: runtime({
          effectiveState: 'ejected',
          reason: 'failure',
          since: T0,
          recoverAt: T0 + 60_000,
          needsManual: true,
          models: [
            modelRuntime({
              model: 'a',
              effectiveState: 'ejected',
              reason: 'failure',
              since: T0,
              recoverAt: T0 + 60_000,
            }),
            modelRuntime({
              model: 'b',
              effectiveState: 'ejected',
              reason: 'model_not_found',
              since: T0 + 1000,
              needsManual: true,
            }),
          ],
        }),
      }),
    ]);

    renderWith('/upstreams', <Upstreams />);

    expect(await screen.findByText('全挂')).toBeInTheDocument();
    expect(screen.getByText('下架 · 上游故障')).toBeInTheDocument();
    expect(screen.getByText('需人工处理')).toBeInTheDocument();
    // 两个模型的原因不同：不合并成一行，各自带模型名。
    expect(screen.getByText('a：').closest('div')).toHaveTextContent(/自 .*等待试探$/);
    expect(screen.getByText('b：').closest('div')).toHaveTextContent(/自 .*需人工处理后恢复$/);
    expect(screen.getByText('模型不存在')).toBeInTheDocument();
  });

  it('整个上游因凭据失效被下架时，各模型的原因与时间相同，合并成一行', async () => {
    vi.spyOn(api, 'listUpstreams').mockResolvedValue([
      upstream({
        models: ['a', 'b'],
        runtime: runtime({
          effectiveState: 'ejected',
          reason: 'credential_invalid',
          since: T0,
          needsManual: true,
          lastErrorHint: 'HTTP 401 Unauthorized',
          models: [
            modelRuntime({
              model: 'a',
              effectiveState: 'ejected',
              reason: 'credential_invalid',
              since: T0,
              needsManual: true,
            }),
            modelRuntime({
              model: 'b',
              effectiveState: 'ejected',
              reason: 'credential_invalid',
              since: T0,
              needsManual: true,
            }),
          ],
        }),
      }),
    ]);

    renderWith('/upstreams', <Upstreams />);

    expect(await screen.findByText('下架 · 凭据失效')).toBeInTheDocument();
    expect(screen.getByText(/^自 .*需人工处理后恢复$/)).toBeInTheDocument();
    expect(screen.queryByText('a：')).not.toBeInTheDocument();
  });

  it('立即检测对每个模型各给一个结果（规格 FR-025）', async () => {
    vi.spyOn(api, 'listUpstreams').mockResolvedValue([upstream({ name: '中转站', models: ['a', 'b'] })]);
    vi.spyOn(api, 'probeUpstream').mockResolvedValue({
      ok: false,
      status: 404,
      durationMs: 1500,
      inputTokens: 199,
      outputTokens: 1,
      errorHint: 'model not found',
      results: [
        { model: 'a', ok: true, status: 200, durationMs: 957, inputTokens: 199, outputTokens: 1, errorHint: '' },
        {
          model: 'b',
          ok: false,
          status: 404,
          durationMs: 500,
          inputTokens: null,
          outputTokens: null,
          errorHint: 'model not found',
        },
      ],
    });

    renderWith('/upstreams', <Upstreams />);
    fireEvent.click(await screen.findByRole('button', { name: '立即检测' }));

    const dialog = await screen.findByRole('dialog');
    expect(await within(dialog).findByText('共 2 个模型，1 个检测成功')).toBeInTheDocument();
    // Descriptions 也用表格排版，所以按模型名找到各自的行再核对。
    const rowA = within(dialog).getByText('a').closest('tr');
    const rowB = within(dialog).getByText('b').closest('tr');
    if (!rowA || !rowB) throw new Error('检测结果的表格里没有两个模型的行');
    expect(within(rowA).getByText('成功')).toBeInTheDocument();
    expect(within(rowA).getByText('200')).toBeInTheDocument();
    expect(within(rowA).getByText('199 / 1')).toBeInTheDocument();
    expect(within(rowB).getByText('失败')).toBeInTheDocument();
    expect(within(rowB).getByText('404')).toBeInTheDocument();
    expect(within(rowB).getByText('model not found')).toBeInTheDocument();
  });
});
