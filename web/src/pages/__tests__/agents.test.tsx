import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError, api } from '../../api';
import { agent, agentFound, agentTier, codexAgent, group } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import Agents from '../Agents';

const PLAIN = 'sk-tgw-plain-5f3a9c17e2b48d60';

// antd 会在两个汉字的按钮文字中间插一个空格（「复制」显示成「复 制」），所以按钮名用正则匹配。
const named = (text: string) => new RegExp(`^\\s*${[...text].join('\\s*')}\\s*$`);

type Profile = ReturnType<typeof agent>;

const GROUPS = [group({ id: 7, modelName: 'coding-standard' }), group({ id: 8, modelName: 'coding-cheap' })];
const DISABLED = agent({ enabled: false, unattendedAck: false, key: null, main: null });
const WITH_SUB = agent({
  subagent: agentTier({
    groupId: 8,
    groupLabel: 'coding-cheap',
    modelName: 'coding-cheap',
    usage: { requests: 830, inputTokens: 90_210, outputTokens: 12_345 },
  }),
});

/**
 * 有状态的假后端：list 始终返回 server 的当前内容，写操作的桩负责改它。
 * 页面在写操作成功后重新拉取列表，拿到的就是更新后的数据——与真实后端一致，不依赖时序。
 */
let server: Profile[];

function serve(initial: Profile[]) {
  server = initial;
  vi.spyOn(api, 'list').mockImplementation(async () => server.map((a) => ({ ...a })));
}

/** 写操作的桩：成功后把该 id 的 agent 换成 next（可以是根据入参算出的函数），并返回它。 */
function writes<A = undefined>(next: Profile | ((arg: A) => Profile)) {
  return (id: number, arg?: A) => {
    const value = typeof next === 'function' ? (next as (arg: A) => Profile)(arg as A) : next;
    server = server.map((a) => (a.id === id ? value : a));
    return Promise.resolve(value);
  };
}

/** 在下拉里选一个 token group（antd Select：先点开，再点选项）。 */
async function pickGroup(control: HTMLElement, title: string) {
  fireEvent.mouseDown(control);
  fireEvent.click(await screen.findByTitle(title));
}

describe('agent 配置页', () => {
  beforeEach(() => {
    vi.spyOn(api, 'listGroups').mockResolvedValue(GROUPS);
    serve([]);
  });

  it('扫描会把找到的 agent 列出来，并标出哪些已登记', async () => {
    serve([agent()]);
    vi.spyOn(api, 'scan').mockResolvedValue({
      found: [
        agentFound(),
        agentFound({ kind: 'codex', name: 'codex', exePath: 'C:\\npm\\codex.cmd', version: '0.166.0' }),
      ],
      registered: [1],
    });

    renderWith('/agents', <Agents />);
    fireEvent.click(await screen.findByRole('button', { name: named('扫描本机') }));

    await waitFor(() => expect(api.scan).toHaveBeenCalled());
    const table = (await screen.findByText('扫描结果')).closest('.ant-card') as HTMLElement;
    expect(await within(table).findByText('0.166.0')).toBeInTheDocument();
    expect(within(table).getByText('2.1.325')).toBeInTheDocument();
    // 同一个可执行文件 → 已登记，不给「登记」按钮；另一个可以登记
    expect(within(table).getAllByText('已登记')).toHaveLength(1);
    expect(within(table).getAllByRole('button', { name: named('登记') })).toHaveLength(1);
  });

  it('扫描进行中按钮忙碌；失败时提示原因并可重试', async () => {
    let reject!: (err: unknown) => void;
    vi.spyOn(api, 'scan').mockReturnValue(
      new Promise((_, rej) => {
        reject = rej;
      }),
    );
    renderWith('/agents', <Agents />);
    fireEvent.click(await screen.findByRole('button', { name: named('扫描本机') }));

    // antd 的 loading 按钮不带原生 disabled 属性；真正要保证的是「忙碌时再点不会重复扫描」
    await waitFor(() => expect(screen.getByText('扫描中')).toBeInTheDocument());
    fireEvent.click(screen.getByText('扫描中').closest('button')!);
    expect(api.scan).toHaveBeenCalledTimes(1);
    reject(new ApiError(500, 'internal', '扫描失败：权限不足'));
    expect(await screen.findByText(/扫描失败：权限不足/)).toBeInTheDocument();
    await waitFor(() => expect(screen.getByRole('button', { name: named('扫描本机') })).toBeEnabled());
  });

  it('登记一个扫描结果', async () => {
    vi.spyOn(api, 'scan').mockResolvedValue({ found: [agentFound()], registered: [] });
    vi.spyOn(api, 'create').mockImplementation(async (input) => {
      const made = agent({ ...input, enabled: false, key: null, main: null });
      server = [...server, made];
      return made;
    });
    renderWith('/agents', <Agents />);
    fireEvent.click(await screen.findByRole('button', { name: named('扫描本机') }));

    fireEvent.click(await screen.findByRole('button', { name: named('登记') }));
    await waitFor(() =>
      expect(api.create).toHaveBeenCalledWith({
        kind: 'claude-code',
        name: 'claude-code',
        exePath: 'C:\\Users\\me\\AppData\\Roaming\\npm\\claude.cmd',
        version: '2.1.325',
      }),
    );
    expect(await screen.findByText('未启用')).toBeInTheDocument();
  });

  it('未勾选确认时「确认启用」不可用；未选组时也不可用（规格 FR-107）', async () => {
    serve([DISABLED]);
    const enable = vi.spyOn(api, 'enable');
    renderWith('/agents', <Agents />);
    fireEvent.click(await screen.findByRole('button', { name: named('启用') }));
    const dialog = await screen.findByRole('dialog');

    const confirm = () => within(dialog).getByRole('button', { name: named('确认启用') });
    expect(confirm()).toBeDisabled();
    // 只勾选、不选组
    fireEvent.click(within(dialog).getByRole('checkbox'));
    expect(confirm()).toBeDisabled();
    // 只选组、不勾选
    fireEvent.click(within(dialog).getByRole('checkbox'));
    await pickGroup(within(dialog).getByLabelText('主配置的 Token组'), 'coding-standard');
    expect(confirm()).toBeDisabled();
    // 两者都齐
    fireEvent.click(within(dialog).getByRole('checkbox'));
    expect(confirm()).toBeEnabled();
    // 风险说明明确写出 agent 会跳过它自身的权限确认
    expect(within(dialog).getByText(/跳过它自身的权限确认/)).toBeInTheDocument();
    expect(within(dialog).getByText(/读写文件、执行命令/)).toBeInTheDocument();
    expect(enable).not.toHaveBeenCalled();
  });

  it('启用成功后只在对话框里显示一次 Key 明文，可复制；关闭后明文离开页面（规格 FR-105）', async () => {
    serve([DISABLED]);
    vi.spyOn(api, 'enable').mockImplementation(async (id) => {
      const enabled = agent();
      server = server.map((a) => (a.id === id ? enabled : a));
      return {
        id,
        enabled: true,
        baseUrl: enabled.baseUrl,
        keyPlaintext: PLAIN,
        keyHint: enabled.key?.hint ?? '',
      };
    });
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });

    renderWith('/agents', <Agents />);
    fireEvent.click(await screen.findByRole('button', { name: named('启用') }));
    const dialog = await screen.findByRole('dialog');
    fireEvent.click(within(dialog).getByRole('checkbox'));
    await pickGroup(within(dialog).getByLabelText('主配置的 Token组'), 'coding-standard');
    fireEvent.click(within(dialog).getByRole('button', { name: named('确认启用') }));

    await waitFor(() => expect(api.enable).toHaveBeenCalledWith(1, { ackUnattended: true, mainGroupId: 7 }));
    // 明文在一个只读输入框里（便于选中），所以按显示值查
    expect(await screen.findByDisplayValue(PLAIN)).toBeInTheDocument();
    // 掩码与接入地址一并展示
    const shown = screen.getByRole('dialog');
    expect(within(shown).getByText(/sk-tgw-…a1b2/)).toBeInTheDocument();
    expect(within(shown).getByText(/http:\/\/127\.0\.0\.1:8787/)).toBeInTheDocument();

    fireEvent.click(within(shown).getByRole('button', { name: named('复制') }));
    await waitFor(() => expect(writeText).toHaveBeenCalledWith(PLAIN));

    fireEvent.click(screen.getByRole('button', { name: named('我已保存') }));
    // 关掉就直接卸载：明文必须立刻离开页面，而不是藏在一个看不见的节点里
    await waitFor(() => expect(screen.queryByDisplayValue(PLAIN)).not.toBeInTheDocument());
    expect(document.body.textContent).not.toContain(PLAIN);
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    // 卡片上只有掩码
    expect(await screen.findByText('sk-tgw-…a1b2')).toBeInTheDocument();
  });

  it('没有任何 token group 时不能启用，并引导先去建 Token组', async () => {
    vi.spyOn(api, 'listGroups').mockResolvedValue([]);
    serve([DISABLED]);
    renderWith('/agents', <Agents />);
    expect(await screen.findByRole('button', { name: named('启用') })).toBeDisabled();
    expect(screen.getByText(/先到「Token组」页建一个/)).toBeInTheDocument();
  });

  it('设置子 agent 配置后 key.hint 不变，两档并排显示各自的模型名与用量（规格 FR-146）', async () => {
    serve([agent()]);
    vi.spyOn(api, 'setSubagent').mockImplementation(writes(() => WITH_SUB));
    renderWith('/agents', <Agents />);
    expect(await screen.findByText('sk-tgw-…a1b2')).toBeInTheDocument();
    // 上方写明两档共用同一个 Key
    expect(screen.getByText(/两档共用同一个 Key，靠模型名分流/)).toBeInTheDocument();
    expect(screen.getByText(/未配置，子 agent 与父 agent 用同一个组/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: named('设置') }));
    const dialog = await screen.findByRole('dialog');
    await pickGroup(within(dialog).getByLabelText('子 agent 配置的 Token组'), 'coding-cheap');
    fireEvent.click(within(dialog).getByRole('button', { name: named('保存') }));

    await waitFor(() => expect(api.setSubagent).toHaveBeenCalledWith(1, 8));
    // 两档各自的模型名都在（groupLabel 与 modelName 相等，所以各出现两次）
    await waitFor(() => expect(screen.getAllByText('coding-cheap')).toHaveLength(2));
    expect(screen.getAllByText('coding-standard')).toHaveLength(2);
    expect(screen.queryByText(/未配置，子 agent 与父 agent 用同一个组/)).not.toBeInTheDocument();
    // 两档各自的用量
    expect(screen.getByText(/累计 120 次/)).toHaveTextContent('累计 120 次 · 输入 4.5K · 输出 987 Token');
    expect(screen.getByText(/累计 830 次/)).toHaveTextContent('累计 830 次 · 输入 90.2K · 输出 12.3K Token');
    // Key 没有换：掩码不变
    expect(screen.getByText('sk-tgw-…a1b2')).toBeInTheDocument();
    expect(document.body.textContent).not.toContain(PLAIN);
  });

  it('与主配置相同的组在下拉里灰掉，选不了（服务端另有 group_unchanged 兜底）', async () => {
    serve([agent()]);
    const setSubagent = vi.spyOn(api, 'setSubagent');
    renderWith('/agents', <Agents />);
    await screen.findByText('sk-tgw-…a1b2');

    fireEvent.click(screen.getByRole('button', { name: named('设置') }));
    const dialog = await screen.findByRole('dialog');
    fireEvent.mouseDown(within(dialog).getByLabelText('子 agent 配置的 Token组'));
    const same = await screen.findByTitle('coding-standard');
    expect(same.closest('.ant-select-item-option-disabled')).not.toBeNull();
    expect(setSubagent).not.toHaveBeenCalled();
  });

  it('服务端拒绝时（例如组已被删除），对话框留着并显示 error.message', async () => {
    serve([agent()]);
    vi.spyOn(api, 'setSubagent').mockRejectedValue(new ApiError(422, 'group_invalid', 'token group 不存在'));
    renderWith('/agents', <Agents />);
    await screen.findByText('sk-tgw-…a1b2');

    fireEvent.click(screen.getByRole('button', { name: named('设置') }));
    const dialog = await screen.findByRole('dialog');
    await pickGroup(within(dialog).getByLabelText('子 agent 配置的 Token组'), 'coding-cheap');
    fireEvent.click(within(dialog).getByRole('button', { name: named('保存') }));

    expect(await screen.findByText(/token group 不存在/)).toBeInTheDocument();
    // 失败后对话框留着，使用者可以换个组
    expect(screen.getByRole('dialog')).toBeInTheDocument();
  });

  it('清除子 agent 配置：subagent 回到「未配置」，Key 不变', async () => {
    serve([WITH_SUB]);
    vi.spyOn(api, 'clearSubagent').mockImplementation(writes(agent()));
    renderWith('/agents', <Agents />);
    expect((await screen.findAllByText('coding-cheap')).length).toBeGreaterThan(0);

    fireEvent.click(screen.getByRole('button', { name: named('清除') }));
    fireEvent.click(await screen.findByRole('button', { name: named('确认清除') }));

    await waitFor(() => expect(api.clearSubagent).toHaveBeenCalledWith(1));
    await waitFor(() => expect(screen.queryByText('coding-cheap')).not.toBeInTheDocument());
    expect(screen.getByText(/未配置，子 agent 与父 agent 用同一个组/)).toBeInTheDocument();
    expect(screen.getByText('sk-tgw-…a1b2')).toBeInTheDocument();
  });

  it('Codex 的子 agent 一档不可操作：灰掉并写明原因（规格 Assumptions）', async () => {
    serve([codexAgent({ enabled: true, unattendedAck: true, main: agentTier() })]);
    renderWith('/agents', <Agents />);

    expect(await screen.findByText(/^v0\.166\.0$/)).toBeInTheDocument();
    expect(screen.getByText(/这种 agent 不支持子 agent 配置/)).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: named('设置') })).not.toBeInTheDocument();
    expect(screen.queryByLabelText('子 agent 配置的 Token组')).not.toBeInTheDocument();
    // 主配置一档照常可以更换
    expect(screen.getByRole('button', { name: named('更换') })).toBeInTheDocument();
  });

  it('已启用的 agent 可以停用；停用后 Key 掩码消失、可以重新启用', async () => {
    serve([agent()]);
    vi.spyOn(api, 'disable').mockImplementation(writes(DISABLED));
    renderWith('/agents', <Agents />);
    expect(await screen.findByText('sk-tgw-…a1b2')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: named('停用') }));
    fireEvent.click(await screen.findByRole('button', { name: named('确认停用') }));

    await waitFor(() => expect(api.disable).toHaveBeenCalledWith(1));
    await waitFor(() => expect(screen.queryByText('sk-tgw-…a1b2')).not.toBeInTheDocument());
    expect(await screen.findByRole('button', { name: named('启用') })).toBeInTheDocument();
  });

  it('修改启动参数：最长运行时长、并发上限、命令行模板', async () => {
    serve([agent()]);
    vi.spyOn(api, 'patch').mockImplementation(
      writes((input: { maxRunMs?: number | null; maxConcurrent?: number | null; cmdTemplate?: string }) =>
        agent({
          maxRunMs: input.maxRunMs ?? null,
          maxConcurrent: input.maxConcurrent ?? null,
          cmdTemplate: input.cmdTemplate ?? '',
        }),
      ),
    );
    renderWith('/agents', <Agents />);
    fireEvent.click(await screen.findByRole('button', { name: named('参数') }));

    const dialog = await screen.findByRole('dialog');
    fireEvent.change(within(dialog).getByLabelText('最长运行时长（毫秒）'), { target: { value: '3600000' } });
    fireEvent.change(within(dialog).getByLabelText('并发上限'), { target: { value: '2' } });
    fireEvent.change(within(dialog).getByLabelText('命令行模板'), { target: { value: 'my-claude --fast' } });
    fireEvent.click(within(dialog).getByRole('button', { name: named('保存') }));

    await waitFor(() =>
      expect(api.patch).toHaveBeenCalledWith(1, {
        maxRunMs: 3600000,
        maxConcurrent: 2,
        cmdTemplate: 'my-claude --fast',
      }),
    );
    expect(await screen.findByText(/3,600,000 毫秒/)).toBeInTheDocument();
    expect(screen.getByText(/my-claude --fast/)).toBeInTheDocument();
    expect(screen.getByText('0 / 2')).toBeInTheDocument();
  });

  it('删除仍有任务的 agent 被拒时，显示服务端的说明', async () => {
    serve([DISABLED]);
    vi.spyOn(api, 'delete').mockRejectedValue(
      new ApiError(409, 'agent_in_use', '仍有未结束的任务指定了这个 agent，请先取消或等待它们结束'),
    );
    renderWith('/agents', <Agents />);
    fireEvent.click(await screen.findByRole('button', { name: named('删除') }));
    fireEvent.click(await screen.findByRole('button', { name: named('确认删除') }));

    await waitFor(() => expect(api.delete).toHaveBeenCalledWith(1));
    expect(await screen.findByText(/仍有未结束的任务指定了这个 agent/)).toBeInTheDocument();
    expect(screen.getByText('未启用')).toBeInTheDocument();
  });

  it('已启用的 agent 不能删除（按钮灰掉）', async () => {
    serve([agent()]);
    renderWith('/agents', <Agents />);
    expect(await screen.findByRole('button', { name: named('删除') })).toBeDisabled();
  });
});
