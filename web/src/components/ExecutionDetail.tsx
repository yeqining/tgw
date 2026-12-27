// 受管任务详情的执行分区（006 契约 t510.md 第 3 至 5 节）：步骤、待办、文件、验收。
// 步骤：预算、执行进程、跨轮事件游标追平；待办：五种待办的决定与收紧权限；文件：必交对照与回执；
// 验收：复用 AcceptancePanel，并并列执行轮次与验收轮次。

import { Alert, Button, Descriptions, Space, Table, Tabs, Tag, Typography } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import type { ReactNode } from 'react';
import { useCallback, useEffect, useRef, useState } from 'react';
import type { ExecutionEventItem, ExecutionSnapshot, TaskDetail } from '../api/types';
import { useExecutionEvents } from '../hooks/useExecutionEvents';
import { useOnline } from '../hooks/useOnline';
import { fmtTime } from '../lib/format';
import { contextSummary, executionLabel, policySummary, waitReasonLabel } from '../lib/execution';
import { ExecutionContext } from './ExecutionContext';
import { ExecutionFiles } from './ExecutionFiles';
import { ExecutionPendingSection, ExecutionSessionSection, RestrictPolicyModal } from './ExecutionPending';
import { TaskRunsTable } from './TaskRunsTable';

const TERMINAL = new Set(['done', 'failed', 'cancelled']);

const eventColumns: ColumnsType<ExecutionEventItem> = [
  { title: '序号', dataIndex: 'seq', key: 'seq', width: 70, render: (v: number) => `#${v}` },
  { title: '轮次', dataIndex: 'round', key: 'round', width: 60 },
  {
    title: '时间',
    dataIndex: 'at',
    key: 'at',
    width: 155,
    render: (v: number) => <span className="nowrap">{fmtTime(v)}</span>,
  },
  {
    title: '运行',
    dataIndex: 'runId',
    key: 'runId',
    width: 120,
    render: (v: string | null) => (v ? <code style={{ wordBreak: 'break-all', fontSize: 12 }}>{v}</code> : '—'),
  },
  {
    title: '种类',
    dataIndex: 'kind',
    key: 'kind',
    width: 110,
    render: (v: string) => <Tag>{executionLabel(v)}</Tag>,
  },
  {
    title: '摘要',
    dataIndex: 'summary',
    key: 'summary',
    render: (v: string) => <span style={{ wordBreak: 'break-word' }}>{v}</span>,
  },
];

interface Props {
  detail: TaskDetail;
  /** 重新拉取详情与列表（冲突、过期、在线恢复时使用）。 */
  onChanged: () => void;
  /** 202 响应直接带回最新快照。 */
  onSnapshot: (snap: ExecutionSnapshot) => void;
  /** 按当前权限复核资料回执来源时刷新任务详情。 */
  onRecheck?: () => void;
  /** 「验收」分区的实际内容（AcceptancePanel）。 */
  acceptance?: ReactNode;
}

function initialTab(detail: TaskDetail): string {
  const ex = detail.execution;
  if (ex?.waitReason) return 'pending';
  if (detail.acceptance && ['reviewing', 'failed', 'error', 'rejected'].includes(detail.acceptance.status)) {
    return 'acceptance';
  }
  return 'steps';
}

export function ExecutionDetail({ detail, onChanged, onSnapshot, onRecheck, acceptance }: Props) {
  const ex = detail.execution;
  const online = useOnline();
  const [activeKey, setActiveKey] = useState<string>(() => initialTab(detail));
  const [restrictOpen, setRestrictOpen] = useState(false);
  const prevWaitRef = useRef(ex?.waitReason ?? '');
  const prevOnlineRef = useRef(online);

  useEffect(() => {
    const reason = ex?.waitReason ?? '';
    if (reason && !prevWaitRef.current) setActiveKey('pending');
    prevWaitRef.current = reason;
  }, [ex?.waitReason]);

  useEffect(() => {
    if (online && !prevOnlineRef.current) onChanged();
    prevOnlineRef.current = online;
  }, [online, onChanged]);

  const handleStale = useCallback(() => onChanged(), [onChanged]);
  const events = useExecutionEvents(detail.id, ex?.minAfter ?? null, ex?.lastSeq ?? null, handleStale);

  if (!ex) return null;

  const pendingCount = ex.pending?.length ?? 0;
  const artifactCount = ex.artifacts?.length ?? 0;
  const contextCount = ex.contextReceipts?.length ?? 0;
  const isTerminal = TERMINAL.has(detail.state);
  const waitReason = ex.waitReason || detail.waitReason || '';

  const vec = (v: { model: number; tool: number; debug: number }) =>
    `模型 ${v.model} / 工具 ${v.tool} / 调试 ${v.debug}`;
  const timeText =
    ex.budget.maxRunMs === null
      ? `已活动 ${Math.round(ex.budget.activeMs / 1000)} 秒（activeMs=${ex.budget.activeMs}）；时限为空：不限时`
      : `已活动 ${Math.round(ex.budget.activeMs / 1000)} 秒（activeMs=${ex.budget.activeMs}）/ 上限 ${Math.round(ex.budget.maxRunMs / 1000)} 秒（maxRunMs=${ex.budget.maxRunMs}）`;

  const stepsTab = (
    <Space direction="vertical" size={12} style={{ width: '100%' }}>
      <Descriptions
        size="small"
        bordered
        column={2}
        items={[
          { key: 'round', label: '当前执行轮次', children: `第 ${ex.round} 轮` },
          { key: 'attempt', label: '尝试次数', children: ex.budget.attempt },
          { key: 'limit', label: '预算上限', span: 2, children: vec(ex.budget.limit) },
          { key: 'used', label: '预算已用', children: vec(ex.budget.used) },
          { key: 'remaining', label: '预算剩余', children: vec(ex.budget.remaining) },
          { key: 'time', label: '活动时长 / 运行时限', span: 2, children: timeText },
          { key: 'policyVersion', label: '策略版本', children: ex.policyVersion },
          { key: 'waitReason', label: '等待原因', children: waitReason ? waitReasonLabel(waitReason) : '无' },
        ]}
      />
      <div>
        <Typography.Text strong>执行进程（{detail.runs.length}）</Typography.Text>
        <div style={{ marginTop: 6 }}>
          <TaskRunsTable runs={detail.runs} />
        </div>
      </div>
      <div>
        <Space size={8} wrap>
          <Typography.Text strong>跨轮事件</Typography.Text>
          {events.cursor !== null && (
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              已合入到序号 #{events.cursor}
              {events.loading ? ' · 正在追平…' : ''}
            </Typography.Text>
          )}
        </Space>
        {events.prefixCleaned && (
          <Alert
            type="info"
            showIcon
            style={{ margin: '6px 0' }}
            message="早期事件已被清理"
            description={`仅保留序号 #${events.cursor ?? ex.minAfter} 之后的历史；更早的事件已超过保留期。`}
          />
        )}
        {events.error && (
          <Alert
            type="error"
            showIcon
            style={{ margin: '6px 0' }}
            message="事件读取失败"
            description={`${events.error}。已读位置保留在序号 #${events.cursor ?? ex.minAfter}。`}
            action={
              <Button size="small" onClick={events.retry}>
                重试
              </Button>
            }
          />
        )}
        {!events.ready && !events.error ? (
          <Typography.Text type="secondary">加载事件中…</Typography.Text>
        ) : (
          <Table<ExecutionEventItem>
            rowKey="seq"
            size="small"
            style={{ marginTop: 6 }}
            columns={eventColumns}
            dataSource={events.events}
            pagination={false}
            scroll={{ x: 700 }}
            locale={{ emptyText: '还没有跨轮事件' }}
          />
        )}
      </div>
    </Space>
  );

  const pendingTab = (
    <ExecutionPendingSection
      taskId={detail.id}
      execution={ex}
      online={online}
      onSnapshot={onSnapshot}
      onStale={onChanged}
    />
  );

  const filesTab = <ExecutionFiles policy={ex.policy} artifacts={ex.artifacts} receipts={ex.receipts} />;
  const contextTab = (
    <ExecutionContext context={ex.context} receipts={ex.contextReceipts ?? []} onRecheck={onRecheck ?? onChanged} />
  );

  const rounds = detail.acceptanceHistory ?? [];
  const acceptanceTab = (
    <Space direction="vertical" size={12} style={{ width: '100%' }}>
      <Descriptions
        size="small"
        bordered
        column={1}
        title="执行轮次与验收轮次"
        items={[
          {
            key: 'exec',
            label: '执行轮次',
            children: `当前第 ${ex.round} 轮；共 ${detail.runs.length} 个执行进程`,
          },
          {
            key: 'acc',
            label: '验收轮次',
            children: detail.acceptance
              ? `当前第 ${detail.acceptance.round} 轮（来源：${detail.acceptance.source}）`
              : '无验收方案',
          },
          {
            key: 'history',
            label: '历史验收',
            children: rounds.length ? rounds.map((r) => `第 ${r.round} 轮 ${r.status}`).join('；') : '暂无验收记录',
          },
          {
            key: 'notes',
            label: '说明',
            children: '仅重跑检查不启动 agent；外部重交不增加执行轮次；返工会建立新的执行轮次并登记基线。',
          },
          ...(detail.acceptance
            ? []
            : [
                {
                  key: 'noPlan',
                  label: '历史标识',
                  children: <Tag>无验收方案</Tag>,
                },
              ]),
        ]}
      />
      {acceptance}
    </Space>
  );

  return (
    <section className="exec-detail" aria-label="受管执行">
      <div className="exec-detail-head">
        <Space size={8} wrap>
          <Typography.Text strong>受管执行</Typography.Text>
          {waitReason && <Tag color="orange">等待：{waitReasonLabel(waitReason)}</Tag>}
          {ex.policyDigest && (
            <Typography.Text
              type="secondary"
              className="mono"
              style={{ fontSize: 11 }}
              copyable={{ text: ex.policyDigest }}
            >
              策略摘要 {ex.policyDigest.slice(0, 12)}…
            </Typography.Text>
          )}
        </Space>
        <Space size={8} wrap style={{ width: '100%', marginTop: 4 }}>
          <Typography.Text type="secondary" style={{ fontSize: 12, wordBreak: 'break-word' }}>
            当前范围：{policySummary(ex.policy)}；资料：{contextSummary(ex.context)}
          </Typography.Text>
          {!isTerminal && ex.policy && (
            <Button size="small" disabled={!online} onClick={() => setRestrictOpen(true)}>
              收紧权限
            </Button>
          )}
        </Space>
        <ExecutionSessionSection
          taskId={detail.id}
          round={ex.round}
          version={ex.version}
          session={ex.session}
          online={online}
          onSnapshot={onSnapshot}
          onStale={onChanged}
        />
      </div>

      <Tabs
        size="small"
        activeKey={activeKey}
        onChange={setActiveKey}
        items={[
          { key: 'steps', label: '步骤', children: stepsTab },
          { key: 'pending', label: pendingCount ? `待办（${pendingCount}）` : '待办', children: pendingTab },
          { key: 'files', label: artifactCount ? `文件（${artifactCount}）` : '文件', children: filesTab },
          { key: 'context', label: contextCount ? `资料（${contextCount}）` : '资料', children: contextTab },
          { key: 'acceptance', label: '验收', children: acceptanceTab },
        ]}
      />

      {restrictOpen && ex.policy && (
        <RestrictPolicyModal
          key={`${ex.round}:${ex.version}`}
          taskId={detail.id}
          execution={ex}
          onClose={() => setRestrictOpen(false)}
          onSnapshot={onSnapshot}
          onStale={onChanged}
        />
      )}
    </section>
  );
}
