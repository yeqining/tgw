// 执行记录表：旧 agent 与受管任务共用；受管运行额外列出执行轮次、代次与尝试，并链到网关调用日志。

import { Space, Table, Tag, Typography } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { Link } from 'react-router-dom';
import type { TaskRun } from '../api/types';
import { fmtNumber, fmtTime } from '../lib/format';
import { TASK_QUOTA_KIND_LABEL, TASK_RUN_END_COLOR, TASK_RUN_END_LABEL } from '../lib/labels';

const runColumns: ColumnsType<TaskRun> = [
  {
    title: '次序',
    dataIndex: 'seq',
    key: 'seq',
    width: 170,
    render: (_, r) => (
      <Space size={4} wrap>
        <Typography.Text strong>#{r.seq}</Typography.Text>
        {r.isAutoRetry && <Tag color="orange">自动重试</Tag>}
        {r.resumed && <Tag>续接会话</Tag>}
        {r.executionRound !== undefined && (
          <Tag color="blue">
            第 {r.executionRound} 轮 · 代 {r.generation ?? 1} · 尝试 {r.attempt ?? 1}
          </Tag>
        )}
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

export function TaskRunsTable({ runs }: { runs: TaskRun[] }) {
  return (
    <Table<TaskRun>
      rowKey="runId"
      size="small"
      columns={runColumns}
      scroll={{ x: 700 }}
      dataSource={runs}
      pagination={false}
      locale={{ emptyText: '尚未执行' }}
    />
  );
}
