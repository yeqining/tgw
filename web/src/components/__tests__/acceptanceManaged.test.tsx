import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import type { TaskAcceptance } from '../../api/types';
import { executionPolicy, executionSnapshot, taskDetail } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import { AcceptancePanel } from '../AcceptancePanel';
import { AcceptanceSettings } from '../AcceptanceSettings';

describe('受管待办与验收设置（T510 契约第 2、3 节）', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it('预设可编辑固定与可变路径，并明确项目代码以本机用户权限运行、副本无操作系统级隔离', async () => {
    const config = {
      defaultPlan: null,
      presets: [{ id: 'unit', name: '组件测试', program: 'node', args: ['verify.mjs'], timeoutSec: 120 }],
      version: 1,
    };
    vi.spyOn(api, 'getProjectAcceptance').mockResolvedValue(config);
    const save = vi.spyOn(api, 'putProjectAcceptance').mockResolvedValue(config);
    renderWith('/projects/2?tab=settings', <AcceptanceSettings projectId={2} />);
    expect(await screen.findByText('组件测试')).toBeInTheDocument();
    expect(screen.getByText(/项目代码会以本机用户权限运行/)).toBeInTheDocument();
    expect(screen.getByText(/副本没有操作系统级隔离/)).toBeInTheDocument();
    expect(screen.getByText(/固定输入（受保护路径）：未声明/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: '编辑预设' }));
    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText(/项目代码会以本机用户权限运行/)).toBeInTheDocument();
    fireEvent.change(within(dialog).getByLabelText('固定输入路径（受保护）'), {
      target: { value: 'package-lock.json\nconfig/test.json' },
    });
    fireEvent.change(within(dialog).getByLabelText('可变输入路径（项目代码）'), {
      target: { value: 'src\nscripts' },
    });
    fireEvent.click(within(dialog).getByRole('button', { name: '暂存预设' }));
    expect(
      await screen.findByText(/固定输入（受保护路径）：package-lock\.json、config\/test\.json/),
    ).toBeInTheDocument();
    expect(screen.getByText(/可变输入（项目代码）：src、scripts/)).toBeInTheDocument();
    expect(screen.getByText(/程序与参数：node verify\.mjs · 超时 120 秒/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: '保存验收设置' }));
    await waitFor(() =>
      expect(save).toHaveBeenCalledWith(2, {
        version: 1,
        defaultPlan: null,
        presets: [
          {
            id: 'unit',
            name: '组件测试',
            program: 'node',
            args: ['verify.mjs'],
            timeoutSec: 120,
            report: undefined,
            disabled: false,
            protectedPaths: ['package-lock.json', 'config/test.json'],
            mutablePaths: ['src', 'scripts'],
          },
        ],
      }),
    );
  });

  it('返工前展示执行轮次、基线、授权与新预算', async () => {
    const acceptance: TaskAcceptance = {
      status: 'rejected',
      version: 7,
      round: 2,
      digest: 'demo-digest-1234567890',
      source: 'task',
      reason: '失败任务不可见',
      plan: { mode: 'manual', criteria: ['检查交付'] },
      results: [],
    };
    const detail = taskDetail({
      id: 9,
      state: 'done',
      execution: executionSnapshot({ round: 2, policy: executionPolicy({ writeRoots: ['.'] }) }),
      acceptance,
    });
    renderWith('/tasks/9', <AcceptancePanel detail={detail} onChanged={vi.fn()} />);
    expect(screen.getByText('执行第 2 轮')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: '让 agent 返工' }));
    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText(/基线：当前交付版本 demo-digest-1234/)).toBeInTheDocument();
    expect(within(dialog).getByText(/授权：沿用当前执行范围/)).toBeInTheDocument();
    expect(within(dialog).getByText(/新预算：第 3 轮执行重新分配 模型 32 \/ 工具 64 \/ 调试 3/)).toBeInTheDocument();
  });
});
