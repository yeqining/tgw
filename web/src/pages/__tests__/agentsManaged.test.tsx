import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import { group, managedAgent } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import Agents from '../Agents';

const named = (text: string) => new RegExp(`^\\s*${[...text].join('\\s*')}\\s*$`);

const GROUPS = [group({ id: 7, modelName: 'coding-standard' })];

async function pickGroup(control: HTMLElement, title: string) {
  fireEvent.mouseDown(control);
  fireEvent.click(await screen.findByTitle(title));
}

describe('受管引擎的登记与启用（T510 契约第 2 节）', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    vi.spyOn(api, 'listGroups').mockResolvedValue(GROUPS);
    vi.spyOn(api, 'list').mockResolvedValue([]);
  });

  it('扫描结果把随包引擎与 found 分开；自检通过后可登记，登记只发 kind 与 name', async () => {
    const create = vi.spyOn(api, 'create').mockResolvedValue(managedAgent({ enabled: false, key: null, main: null }));
    vi.spyOn(api, 'scan').mockResolvedValue({
      found: [],
      registered: [],
      managed: {
        version: '0.4.0',
        protocol: 1,
        selfTest: 'ok',
        reason: '',
        capabilities: ['tools', 'patch', 'debug'],
      },
    });
    renderWith('/agents', <Agents />);
    fireEvent.click(await screen.findByRole('button', { name: named('扫描本机') }));
    expect(await screen.findByText('受管引擎（OpenWorker）')).toBeInTheDocument();
    expect(screen.getByText('自检通过')).toBeInTheDocument();
    expect(screen.getByText('版本：0.4.0')).toBeInTheDocument();
    expect(screen.getByText('受管协议：第 1 版')).toBeInTheDocument();
    expect(screen.getByText('能力：tools、patch、debug')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '登记受管引擎' }));
    await waitFor(() => expect(create).toHaveBeenCalledWith({ kind: 'openworker', name: 'OpenWorker' }));
  });

  it('自检失败显示原因与修复入口且不能登记；未随包提供同样给出原因与修复', async () => {
    vi.spyOn(api, 'scan').mockResolvedValue({
      found: [],
      registered: [],
      managed: {
        version: '0.4.0',
        protocol: 1,
        selfTest: 'failed',
        reason: '宿主 --self-test 没有通过',
        capabilities: [],
      },
    });
    renderWith('/agents', <Agents />);
    fireEvent.click(await screen.findByRole('button', { name: named('扫描本机') }));
    expect(await screen.findByText('自检失败')).toBeInTheDocument();
    expect(screen.getByText(/宿主 --self-test 没有通过/)).toBeInTheDocument();
    expect(screen.getByText(/tgw-openworker、openworker-harness 与\s*openworker-manifest\.json/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '登记受管引擎' })).toBeDisabled();
    expect(screen.getByRole('button', { name: '重新扫描' })).toBeInTheDocument();
  });

  it('扫描结果未随包提供受管引擎时显示原因与修复说明', async () => {
    vi.spyOn(api, 'scan').mockResolvedValue({ found: [], registered: [], managed: null });
    renderWith('/agents', <Agents />);
    fireEvent.click(await screen.findByRole('button', { name: named('扫描本机') }));
    expect(await screen.findByText('未随包提供受管引擎')).toBeInTheDocument();
    expect(screen.getByText(/scripts\/build\.ps1/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '重新扫描' })).toBeInTheDocument();
  });

  it('已登记的受管卡片展示 managed 信息并隐藏子 agent 与命令模板；参数只发运行时限与并发', async () => {
    let profile = managedAgent({
      enabled: false,
      unattendedAck: false,
      key: null,
      main: null,
      maxRunMs: null,
      maxConcurrent: null,
    });
    vi.spyOn(api, 'list').mockImplementation(async () => [{ ...profile }]);
    const patch = vi.spyOn(api, 'patch').mockImplementation(async (_id, input) => {
      profile = { ...profile, maxRunMs: input.maxRunMs ?? null, maxConcurrent: input.maxConcurrent ?? null };
      return profile;
    });
    renderWith('/agents', <Agents />);
    expect(await screen.findByText('自检通过')).toBeInTheDocument();
    expect(screen.getByText('受管协议')).toBeInTheDocument();
    expect(screen.getByText('第 1 版')).toBeInTheDocument();
    expect(screen.getByText('tools')).toBeInTheDocument();
    expect(screen.queryByText('命令行模板')).not.toBeInTheDocument();
    expect(screen.queryByText(/两档共用同一个 Key/)).not.toBeInTheDocument();
    expect(screen.queryByText('子 agent 配置')).not.toBeInTheDocument();
    expect(screen.getByText('主配置')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: named('参数') }));
    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).queryByLabelText('命令行模板')).not.toBeInTheDocument();
    fireEvent.change(within(dialog).getByLabelText('最长运行时长（毫秒）'), { target: { value: '600000' } });
    fireEvent.change(within(dialog).getByLabelText('并发上限'), { target: { value: '2' } });
    fireEvent.click(within(dialog).getByRole('button', { name: named('保存') }));
    await waitFor(() => expect(patch).toHaveBeenCalledWith(3, { maxRunMs: 600_000, maxConcurrent: 2 }));
    expect(await screen.findByText(/600,000 毫秒/)).toBeInTheDocument();
  });

  it('受管引擎启用必须同时确认无人值守与受管风险，并回送 ackManagedRisk:true', async () => {
    const profile = managedAgent({ enabled: false, unattendedAck: false, key: null, main: null });
    vi.spyOn(api, 'list').mockResolvedValue([profile]);
    const enable = vi.spyOn(api, 'enable').mockResolvedValue({
      id: 3,
      enabled: true,
      baseUrl: 'http://127.0.0.1:8787',
      keyPlaintext: 'sk-tgw-managed-once',
      keyHint: 'sk-tgw-…once',
    });
    renderWith('/agents', <Agents />);
    fireEvent.click(await screen.findByRole('button', { name: named('启用') }));
    const dialog = await screen.findByRole('dialog');
    // 受管风险说明覆盖读取、送往上游、写入与费用
    expect(within(dialog).getByText(/读取任务指定的目录/)).toBeInTheDocument();
    expect(within(dialog).getByText(/送往上游模型并消耗费用/)).toBeInTheDocument();
    expect(within(dialog).getByText(/写入文件/)).toBeInTheDocument();
    const confirm = within(dialog).getByRole('button', { name: named('确认启用') });
    expect(confirm).toBeDisabled();
    const boxes = within(dialog).getAllByRole('checkbox');
    expect(boxes).toHaveLength(2);
    await pickGroup(within(dialog).getByLabelText('主配置的 Token组'), 'coding-standard');
    fireEvent.click(boxes[0]);
    expect(confirm).toBeDisabled();
    fireEvent.click(boxes[1]);
    expect(confirm).toBeEnabled();
    fireEvent.click(confirm);
    await waitFor(() =>
      expect(enable).toHaveBeenCalledWith(3, {
        ackUnattended: true,
        mainGroupId: 7,
        ackManagedRisk: true,
      }),
    );
  });

  it('受管引擎自检失败时不能启用，卡片与对话框都给出原因与修复入口', async () => {
    const profile = managedAgent({
      enabled: false,
      key: null,
      main: null,
      managed: {
        version: '0.4.0',
        protocol: 1,
        selfTest: 'failed',
        reason: '宿主 --self-test 没有通过',
        capabilities: [],
      },
    });
    vi.spyOn(api, 'list').mockResolvedValue([profile]);
    renderWith('/agents', <Agents />);
    expect(await screen.findByRole('button', { name: named('启用') })).toBeDisabled();
    expect(screen.getAllByText(/宿主 --self-test 没有通过/).length).toBeGreaterThanOrEqual(1);
    expect(screen.getByText(/重新部署后到「agent」页点击「扫描本机」/)).toBeInTheDocument();
  });
});
