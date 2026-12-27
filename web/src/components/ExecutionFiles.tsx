// 受管任务的「文件」分区（006 契约 t510.md 第 3 节）：
// 用 artifacts[] 对照必交要求，用 receipts[] 列出跨轮写入与调试回执（含非必交写入）。
// 外部交付及沿用项显示 deliverySource、fromAcceptanceRound 和 fromSource；不凭文件存在推断写入成功。

import { Alert, Empty, Space, Table, Tag, Typography } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import type { ExecutionArtifact, ExecutionPolicy, ExecutionReceipt } from '../api/types';
import { executionLabel } from '../lib/execution';

const ARTIFACT_COLOR: Record<string, string> = {
  delivered: 'green',
  missing: 'red',
  unfulfilled: 'orange',
  changed: 'orange',
};

const RECEIPT_COLOR: Record<string, string> = {
  confirmed: 'green',
  denied: 'default',
  unknown: 'orange',
  failed: 'red',
  running: 'processing',
};

const artifactColumns: ColumnsType<ExecutionArtifact> = [
  {
    title: '路径',
    dataIndex: 'path',
    key: 'path',
    render: (v: string) => <code style={{ wordBreak: 'break-all' }}>{v}</code>,
  },
  {
    title: '要求方式',
    dataIndex: 'change',
    key: 'change',
    width: 90,
    render: (v: string) => executionLabel(v),
  },
  {
    title: '核对结果',
    dataIndex: 'status',
    key: 'status',
    width: 100,
    render: (v: string) => <Tag color={ARTIFACT_COLOR[v] ?? 'default'}>{executionLabel(v)}</Tag>,
  },
  {
    title: '来源',
    dataIndex: 'source',
    key: 'source',
    width: 100,
    render: (v: string) => executionLabel(v),
  },
  {
    title: '交付来源',
    dataIndex: 'deliverySource',
    key: 'deliverySource',
    width: 100,
    render: (v?: string) => (v ? executionLabel(v) : '—'),
  },
  {
    title: '沿用来源',
    key: 'carried',
    width: 130,
    render: (_, a) =>
      a.fromAcceptanceRound
        ? `第 ${a.fromAcceptanceRound} 轮${a.fromSource ? ' · ' + executionLabel(a.fromSource) : ''}`
        : a.fromSource
          ? executionLabel(a.fromSource)
          : '—',
  },
  {
    title: '基线 / 当前摘要',
    key: 'digests',
    render: (_, a) => (
      <div style={{ fontSize: 11, wordBreak: 'break-all' }}>
        <div>前：{a.before || '—'}</div>
        <div>后：{a.after || '—'}</div>
      </div>
    ),
  },
];

const receiptColumns: ColumnsType<ExecutionReceipt> = [
  { title: '轮次', dataIndex: 'round', key: 'round', width: 60 },
  {
    title: '运行',
    dataIndex: 'runId',
    key: 'runId',
    width: 120,
    render: (v: string) => <code style={{ wordBreak: 'break-all', fontSize: 12 }}>{v || '—'}</code>,
  },
  { title: '工具', dataIndex: 'tool', key: 'tool', width: 100 },
  {
    title: '目标',
    dataIndex: 'target',
    key: 'target',
    render: (v: string) => <code style={{ wordBreak: 'break-all', fontSize: 12 }}>{v || '—'}</code>,
  },
  {
    title: '状态',
    dataIndex: 'status',
    key: 'status',
    width: 90,
    render: (v: string) => <Tag color={RECEIPT_COLOR[v] ?? 'default'}>{executionLabel(v)}</Tag>,
  },
  {
    title: '结果码',
    dataIndex: 'resultCode',
    key: 'resultCode',
    width: 100,
    render: (v: string) => executionLabel(v),
  },
  {
    title: '摘要',
    dataIndex: 'summary',
    key: 'summary',
    render: (_, r) => (
      <div style={{ fontSize: 12, wordBreak: 'break-word' }}>
        <div>{r.summary || '—'}</div>
        {r.change && <div>方式：{executionLabel(r.change)}</div>}
        {(r.before || r.after) && (
          <div className="mono" style={{ fontSize: 11, wordBreak: 'break-all' }}>
            写前：{r.before || '—'} → 写后：{r.after || '—'}
          </div>
        )}
        {r.diff && (
          <details>
            <summary>差异摘要</summary>
            <pre style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word', margin: 0 }}>{r.diff}</pre>
          </details>
        )}
      </div>
    ),
  },
];

export function ExecutionFiles({
  policy,
  artifacts,
  receipts,
}: {
  policy?: ExecutionPolicy | null;
  artifacts?: ExecutionArtifact[];
  receipts?: ExecutionReceipt[];
}) {
  const arts = artifacts ?? [];
  const recs = receipts ?? [];
  const required = policy?.requiredFiles ?? [];
  const missing = required.filter((rf) => !arts.some((a) => a.path === rf.path));
  return (
    <Space direction="vertical" size={12} style={{ width: '100%' }}>
      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
        核对结果来自引擎回执与文件核验，不以「文件存在」推断写入成功；外部交付与沿用项会标出来源。
      </Typography.Text>
      {required.length > 0 && (
        <div>
          <Typography.Text strong>必交要求对照</Typography.Text>
          <Space size={6} wrap style={{ marginTop: 4 }}>
            {required.map((rf) => {
              const a = arts.find((item) => item.path === rf.path);
              return (
                <Tag key={`${rf.path}:${rf.change}`} color={a ? (ARTIFACT_COLOR[a.status] ?? 'default') : 'default'}>
                  {rf.path}（{executionLabel(rf.change)}）· {a ? executionLabel(a.status) : '未核对'}
                </Tag>
              );
            })}
          </Space>
          {missing.length > 0 && (
            <Alert
              type="warning"
              showIcon
              style={{ marginTop: 6 }}
              message={`有 ${missing.length} 项必交文件还没有核对结果`}
            />
          )}
        </div>
      )}
      <div>
        <Typography.Text strong>交付物核对（{arts.length}）</Typography.Text>
        {arts.length ? (
          <Table<ExecutionArtifact>
            rowKey={(a) => `${a.path}:${a.change}`}
            size="small"
            style={{ marginTop: 6 }}
            columns={artifactColumns}
            dataSource={arts}
            pagination={false}
            scroll={{ x: 840 }}
          />
        ) : (
          <Empty
            image={Empty.PRESENTED_IMAGE_SIMPLE}
            description="没有需要核对的必交文件"
            style={{ margin: '8px 0' }}
          />
        )}
      </div>
      <div>
        <Typography.Text strong>写入与调试回执（{recs.length}）</Typography.Text>
        {recs.length ? (
          <Table<ExecutionReceipt>
            rowKey={(r) => `${r.round}:${r.runId}:${r.tool}:${r.target}:${r.status}:${r.resultCode}:${r.summary}`}
            size="small"
            style={{ marginTop: 6 }}
            columns={receiptColumns}
            dataSource={recs}
            pagination={false}
            scroll={{ x: 820 }}
          />
        ) : (
          <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginTop: 4 }}>
            还没有写入或调试回执。
          </Typography.Text>
        )}
      </div>
    </Space>
  );
}
