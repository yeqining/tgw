// 任务详情抽屉（tasks.md T153、T162；规格 FR-130、FR-132、US4 场景 9/10、US5 场景 8/9/10）。
//
// 展示：任务描述、优先级（含公平性提升）、agent、规格文档路径（含是否被修改过）、
// 无规格文档警告标识、让路信息、状态变化历史（含 source=restart 显示「重启」、
// fromState==toState 照常列出）、每次执行的起止时间与结果、累计 token 用量、
// 发给 agent 的完整提示词（Key 已掩码）、最近一次执行的输出（可刷新）。

import {
  Alert,
  App,
  Button,
  Descriptions,
  Divider,
  Drawer,
  Popconfirm,
  Select,
  Space,
  Table,
  Tag,
  Typography,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { Link } from 'react-router-dom';
import { AcceptancePanel } from './AcceptancePanel';
import { useState } from 'react';
import { api } from '../api';
import type { Task, TaskDetail, TaskEvent, TaskPriority, TaskRun } from '../api/types';
import { useAction } from '../hooks/useAction';
import { useResource } from '../hooks/useResource';
import { fmtElapsed, fmtNumber, fmtTime, fmtUntil } from '../lib/format';
import {
  SOURCE_LABEL,
  TASK_PRIORITY_COLOR,
  TASK_PRIORITY_LABEL,
  TASK_PRIORITY_OPTIONS,
  TASK_QUOTA_KIND_LABEL,
  TASK_RUN_END_COLOR,
  TASK_RUN_END_LABEL,
  TASK_STATE_COLOR,
  TASK_STATE_LABEL,
} from '../lib/labels';

const TAIL_OPTIONS = [
  { value: 200, label: '最近 200 行' },
  { value: 500, label: '最近 500 行' },
  { value: 2000, label: '最近 2000 行' },
];

const PAUSABLE = new Set(['queued', 'running', 'waiting_quota', 'yielding']);
const RESUMABLE = new Set(['paused', 'yielding']);
const TERMINAL = new Set(['done', 'failed', 'cancelled']);

interface DrawerProps {
  taskId: number | null;
  onClose: () => void;
  /** 在抽屉内执行了操作（暂停/继续/重试/取消/改优先级）后通知外层刷新列表。 */
  onChanged?: () => void;
}

export function TaskDetailDrawer({ taskId, onClose, onChanged }: DrawerProps) {
  return (
    <Drawer
      open={taskId !== null}
      onClose={onClose}
      width={760}
      title={taskId !== null ? `任务 #${taskId}` : '任务详情'}
      destroyOnHidden
    >
      {taskId !== null && <TaskDetailBody key={taskId} taskId={taskId} onChanged={onChanged} />}
    </Drawer>
  );
}

function TaskDetailBody({ taskId, onChanged }: { taskId: number; onChanged?: () => void }) {
  const { run, busy } = useAction();
  const { message } = App.useApp();
  const [tailLines, setTailLines] = useState(200);
  const res = useResource(() => api.getTask(taskId, tailLines), [taskId, tailLines], ['tasks.changed', 'reconnected']);

  const detail = res.data;

  const afterAction = () => {
    res.refresh();
    onChanged?.();
  };

  const handlePause = (t: Task) =>
    run(async () => {
      await api.pauseTask(t.id);
      afterAction();
    }, '已暂停');

  const handleResume = (t: Task) =>
    run(async () => {
      const next = await api.resumeTask(t.id);
      afterAction();
      // 规格 FR-143 / 合同 1.5：对 yielding 点继续时若让路规则仍生效，它会再次进入 yielding。
      if (next.state === 'yielding' && next.yieldingTo) {
        message.info(`仍在给任务 #${next.yieldingTo} 让路`);
      } else {
        message.success('已继续');
      }
    });

  const handleRetry = (t: Task) =>
    run(
      async () => {
        await api.retryTask(t.id);
        afterAction();
      },
      t.state === 'waiting_quota' ? '已发起立即重试' : '已重新排队',
    );

  const handleCancel = (t: Task) =>
    run(async () => {
      await api.cancelTask(t.id);
      afterAction();
    }, '已取消');

  const handlePriority = (t: Task, priority: TaskPriority) =>
    run(async () => {
      await api.patchTaskPriority(t.id, priority);
      afterAction();
    }, `优先级已改为「${TASK_PRIORITY_LABEL[priority]}」`);

  if (res.error && !detail) {
    return <Alert type="error" showIcon message="无法读取任务详情" description={res.error} />;
  }
  if (!detail) {
    return <Typography.Text type="secondary">加载中…</Typography.Text>;
  }

  return (
    <TaskDetailContent
      detail={detail}
      busy={busy}
      tailLines={tailLines}
      onTailLinesChange={setTailLines}
      onRefresh={afterAction}
      onPause={() => handlePause(detail)}
      onResume={() => handleResume(detail)}
      onRetry={() => handleRetry(detail)}
      onCancel={() => handleCancel(detail)}
      onPriority={(p) => handlePriority(detail, p)}
    />
  );
}

interface ContentProps {
  detail: TaskDetail;
  busy: boolean;
  tailLines: number;
  onTailLinesChange: (n: number) => void;
  onRefresh: () => void;
  onPause: () => void;
  onResume: () => void;
  onRetry: () => void;
  onCancel: () => void;
  onPriority: (p: TaskPriority) => void;
}

function TaskDetailContent({
  detail,
  busy,
  tailLines,
  onTailLinesChange,
  onRefresh,
  onPause,
  onResume,
  onRetry,
  onCancel,
  onPriority,
}: ContentProps) {
  const isTerminal = TERMINAL.has(detail.state);
  const canPause = PAUSABLE.has(detail.state);
  const canResume = RESUMABLE.has(detail.state);
  const canRetry = detail.state === 'failed' || detail.state === 'waiting_quota';

  const runColumns: ColumnsType<TaskRun> = [
    {
      title: '次序',
      dataIndex: 'seq',
      key: 'seq',
      width: 110,
      render: (_, r) => (
        <Space size={4} wrap>
          <Typography.Text strong>#{r.seq}</Typography.Text>
          {r.isAutoRetry && <Tag color="orange">自动重试</Tag>}
          {r.resumed && <Tag>续接会话</Tag>}
          <Link to={`/calls?taskRunId=${encodeURIComponent(r.runId)}&range=all`}>调用日志</Link>
        </Space>
      ),
    },
    {
      title: '起止时间',
      key: 'time',
      render: (_, r) => (
        <div style={{ fontSize: 12 }}>
          <div>起：{fmtTime(r.startedAt)}</div>
          <div>止：{r.finishedAt ? fmtTime(r.finishedAt) : '执行中'}</div>
        </div>
      ),
    },
    {
      title: '结果',
      key: 'result',
      width: 180,
      render: (_, r) => {
        if (!r.endReason) return <Tag color="processing">执行中</Tag>;
        const label = TASK_RUN_END_LABEL[r.endReason] ?? r.endReason;
        const color = TASK_RUN_END_COLOR[r.endReason] ?? 'default';
        const quotaLabel = r.quotaKind ? (TASK_QUOTA_KIND_LABEL[r.quotaKind] ?? r.quotaKind) : '';
        return (
          <Space direction="vertical" size={2}>
            <Space size={4} wrap>
              <Tag color={color}>{label}</Tag>
              {r.exitCode !== null && <Typography.Text type="secondary">退出码 {r.exitCode}</Typography.Text>}
            </Space>
            {quotaLabel && (
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                {quotaLabel}
              </Typography.Text>
            )}
          </Space>
        );
      },
    },
    {
      title: 'Token（输入 / 输出）',
      key: 'tokens',
      width: 150,
      render: (_, r) =>
        r.inputTokens === null && r.outputTokens === null
          ? '—'
          : `${fmtNumber(r.inputTokens ?? 0)} / ${fmtNumber(r.outputTokens ?? 0)}`,
    },
  ];

  const eventColumns: ColumnsType<TaskEvent> = [
    {
      title: '时间',
      dataIndex: 'at',
      key: 'at',
      width: 155,
      render: (at: number) => <span className="nowrap">{fmtTime(at)}</span>,
    },
    {
      title: '状态变化',
      key: 'transition',
      width: 170,
      render: (_, ev) => {
        const from = TASK_STATE_LABEL[ev.fromState] ?? ev.fromState;
        const to = TASK_STATE_LABEL[ev.toState] ?? ev.toState;
        if (ev.fromState === ev.toState) {
          return (
            <Space size={4}>
              <Tag color={TASK_STATE_COLOR[ev.toState]}>{to}</Tag>
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                状态未变
              </Typography.Text>
            </Space>
          );
        }
        return (
          <span className="nowrap">
            {from} → <b>{to}</b>
          </span>
        );
      },
    },
    {
      title: '原因',
      dataIndex: 'reason',
      key: 'reason',
      render: (reason: string) => reason || '—',
    },
    {
      title: '来源',
      dataIndex: 'source',
      key: 'source',
      width: 76,
      render: (source: string) => {
        const color = source === 'user' ? 'blue' : source === 'restart' ? 'purple' : 'default';
        return <Tag color={color}>{SOURCE_LABEL[source] ?? source}</Tag>;
      },
    },
  ];

  return (
    <Space direction="vertical" size={14} style={{ width: '100%' }}>
      {/* 标题、状态与操作 */}
      <div
        style={{
          display: 'flex',
          justifyContent: 'space-between',
          alignItems: 'flex-start',
          gap: 12,
          flexWrap: 'wrap',
        }}
      >
        <div>
          <Space size={6} wrap style={{ marginBottom: 4 }}>
            <Tag color={TASK_STATE_COLOR[detail.state]}>
              {detail.state === 'done' ? '执行成功' : TASK_STATE_LABEL[detail.state]}
            </Tag>
            <Tag color={TASK_PRIORITY_COLOR[detail.priority]}>优先级：{TASK_PRIORITY_LABEL[detail.priority]}</Tag>
            {detail.effectivePriority !== detail.priority && (
              <Tag color="cyan">有效优先级：{TASK_PRIORITY_LABEL[detail.effectivePriority]}（公平性提升）</Tag>
            )}
            {detail.noSpec && <Tag color="warning">无规格文档</Tag>}
          </Space>
          <Typography.Title level={5} style={{ margin: 0 }}>
            #{detail.id} {detail.title}
          </Typography.Title>
        </div>

        {!isTerminal && (
          <Space size={6} wrap>
            <Select<TaskPriority>
              size="small"
              aria-label="调整优先级"
              value={detail.priority}
              options={TASK_PRIORITY_OPTIONS}
              disabled={busy}
              onChange={onPriority}
              style={{ width: 76 }}
            />
            {canPause && (
              <Button size="small" disabled={busy} onClick={onPause}>
                暂停
              </Button>
            )}
            {canResume && (
              <Button size="small" type="primary" disabled={busy} onClick={onResume}>
                继续
              </Button>
            )}
            {canRetry && (
              <Button size="small" type="primary" disabled={busy} onClick={onRetry}>
                {detail.state === 'waiting_quota' ? '立即重试' : '重试'}
              </Button>
            )}
            <Popconfirm
              title="取消这个任务"
              description="若任务正在执行，agent 进程将被终止；取消后不能恢复。"
              okText="确认取消"
              okButtonProps={{ danger: true }}
              onConfirm={onCancel}
            >
              <Button size="small" danger disabled={busy}>
                取消
              </Button>
            </Popconfirm>
          </Space>
        )}
        {detail.state === 'failed' && (
          <Button size="small" type="primary" disabled={busy} onClick={onRetry}>
            重试
          </Button>
        )}
      </div>

      <AcceptancePanel detail={detail} onChanged={onRefresh} />
      {/* 醒目状态横幅 */}
      {detail.noSpec && (
        <Alert
          type="warning"
          showIcon
          message="此任务跳过规格文档引导"
          description="任务没有关联规格文档，agent 无人值守执行时只依据任务描述与默认提示词。"
        />
      )}

      {detail.state === 'yielding' && (
        <Alert
          type="info"
          showIcon
          message={detail.yieldingTo ? `正在给任务 #${detail.yieldingTo} 让路` : '正在给高优先级任务让路'}
          description={`自 ${fmtTime(detail.stateSince)} 起让路；让路时间不计入等待额度上限，高优先级任务完成后自动恢复。`}
        />
      )}

      {detail.state === 'waiting_quota' && (
        <Alert
          type="warning"
          showIcon
          message="额度不足，等待自动重试"
          description={
            detail.nextRetryAt
              ? `下次重试：${fmtTime(detail.nextRetryAt)}（${fmtUntil(detail.nextRetryAt)}）；已累计等待额度 ${fmtElapsed(detail.waitQuotaMs)}。`
              : `已累计等待额度 ${fmtElapsed(detail.waitQuotaMs)}。`
          }
        />
      )}

      {detail.state === 'failed' && detail.failureReason && (
        <Alert type="error" showIcon message="任务失败" description={detail.failureReason} />
      )}

      {/* 基本信息 */}
      <Descriptions
        size="small"
        bordered
        column={2}
        items={[
          {
            key: 'agent',
            label: 'agent',
            children: detail.agent ? detail.agent.name : detail.agentId ? `#${detail.agentId}` : '默认',
          },
          {
            key: 'retries',
            label: '重试次数',
            children: `自动 ${detail.autoRetryCount} 次 · 手动 ${detail.manualRetryCount} 次`,
          },
          {
            key: 'tokens',
            label: '累计 Token',
            children: `输入 ${fmtNumber(detail.inputTokens)} / 输出 ${fmtNumber(detail.outputTokens)}`,
          },
          {
            key: 'createdAt',
            label: '创建时间',
            children: fmtTime(detail.createdAt),
          },
          {
            key: 'waitAndYield',
            label: '累计等待 / 让路',
            children: `等额度 ${fmtElapsed(detail.waitQuotaMs)} · 让路 ${fmtElapsed(detail.yieldMs)}`,
          },
          {
            key: 'sessionId',
            label: '会话标识',
            children: detail.sessionId ? (
              <Typography.Text className="mono" style={{ fontSize: 12 }}>
                {detail.sessionId}
              </Typography.Text>
            ) : (
              '—'
            ),
          },
          {
            key: 'cwd',
            label: '工作目录',
            span: 2,
            children: (
              <Typography.Text className="mono" style={{ fontSize: 12 }}>
                {detail.cwd}
              </Typography.Text>
            ),
          },
          {
            key: 'spec',
            label: '规格文档',
            span: 2,
            children: detail.noSpec ? (
              <Tag color="warning">无规格文档</Tag>
            ) : (
              <Space direction="vertical" size={4}>
                <Typography.Text className="mono" style={{ fontSize: 12 }}>
                  {detail.specPath || '—'}
                </Typography.Text>
                {detail.specModifiedAt && <Tag color="warning">执行期间被修改（{fmtTime(detail.specModifiedAt)}）</Tag>}
              </Space>
            ),
          },
          {
            key: 'userPrompt',
            label: '任务描述',
            span: 2,
            children: <div style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>{detail.userPrompt}</div>,
          },
        ]}
      />

      {/* 执行记录 */}
      <Divider orientation="left" plain style={{ margin: '4px 0' }}>
        执行记录（{detail.runs.length}）
      </Divider>
      <Table<TaskRun>
        rowKey="runId"
        size="small"
        columns={runColumns}
        scroll={{ x: 630 }}
        dataSource={detail.runs}
        pagination={false}
        locale={{ emptyText: '尚未执行' }}
      />

      {/* 状态变化历史 */}
      <Divider orientation="left" plain style={{ margin: '4px 0' }}>
        状态变化历史（{detail.events.length}）
      </Divider>
      <Table<TaskEvent>
        rowKey={(ev) => `${ev.id}-${ev.at}`}
        size="small"
        columns={eventColumns}
        scroll={{ x: 590 }}
        dataSource={detail.events}
        pagination={false}
        locale={{ emptyText: '暂无事件' }}
      />

      {/* 发给 agent 的完整提示词 */}
      <Divider orientation="left" plain style={{ margin: '4px 0' }}>
        发给 agent 的完整提示词（Key 已掩码）
      </Divider>
      <pre
        className="mono"
        style={{
          margin: 0,
          padding: 12,
          background: '#fafafa',
          border: '1px solid #f0f0f0',
          borderRadius: 6,
          fontSize: 12,
          whiteSpace: 'pre-wrap',
          wordBreak: 'break-word',
          maxHeight: 240,
          overflow: 'auto',
        }}
      >
        {detail.fullPrompt || '（空）'}
      </pre>

      {/* 最近一次执行的输出 */}
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8 }}>
        <Typography.Text strong>最近一次执行的输出</Typography.Text>
        <Space size={8}>
          <Select<number>
            size="small"
            aria-label="输出行数"
            value={tailLines}
            options={TAIL_OPTIONS}
            onChange={onTailLinesChange}
            style={{ width: 128 }}
          />
          <Button size="small" onClick={onRefresh}>
            刷新输出
          </Button>
        </Space>
      </div>
      <pre
        className="mono"
        style={{
          margin: 0,
          padding: 12,
          background: '#141414',
          color: '#e8e8e8',
          borderRadius: 6,
          fontSize: 12,
          whiteSpace: 'pre-wrap',
          wordBreak: 'break-word',
          maxHeight: 320,
          overflow: 'auto',
        }}
      >
        {detail.outputTail || '（暂无输出）'}
      </pre>
    </Space>
  );
}
