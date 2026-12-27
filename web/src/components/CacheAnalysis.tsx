import { Button, Card, Col, Empty, Row, Select, Space, Statistic, Table, Typography } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import type { ReactNode } from 'react';
import { useState } from 'react';
import { api } from '../api';
import type { CacheRow, ModelStats, TimeRange } from '../api/types';
import { useResource } from '../hooks/useResource';
import { fmtNumber, fmtPercent } from '../lib/format';
import { CacheCount, CacheMiss } from './TokenCount';

const reportedRead = (r: CacheRow) => (r.covered ? r.read : null);
const inconsistent = (r: CacheRow) => r.covered > 0 && r.read > r.coveredInput;

const columns: ColumnsType<CacheRow> = [
  {
    title: '上游 / 模型',
    key: 'member',
    render: (_, r) => (
      <>
        {r.upstreamName}
        <br />
        <Typography.Text type="secondary">{r.upstreamModel || '模型未记录'}</Typography.Text>
      </>
    ),
  },
  { title: '成功请求', dataIndex: 'requests', align: 'right', render: fmtNumber },
  { title: '读取覆盖率', key: 'coverage', align: 'right', render: (_, r) => fmtPercent(r.covered, r.requests) },
  {
    title: 'Token 命中率',
    key: 'rate',
    align: 'right',
    render: (_, r) => <strong>{inconsistent(r) ? '—' : fmtPercent(r.read, r.coveredInput)}</strong>,
  },
  { title: '请求命中率', key: 'hits', align: 'right', render: (_, r) => fmtPercent(r.hits, r.covered) },
  { title: '缓存读取', key: 'read', align: 'right', render: (_, r) => <CacheCount value={reportedRead(r)} /> },
  {
    title: '缓存未命中',
    key: 'miss',
    align: 'right',
    render: (_, r) => <CacheMiss input={r.coveredInput} read={reportedRead(r)} />,
  },
  {
    title: '缓存写入',
    key: 'written',
    align: 'right',
    render: (_, r) => <CacheCount value={r.writesReported ? r.written : null} />,
  },
  { title: '会话粘滞率', key: 'reuse', align: 'right', render: (_, r) => fmtPercent(r.reused, r.bound) },
  { title: '更换成员', dataIndex: 'changed', align: 'right', render: fmtNumber },
];

export function CacheAnalysis({
  rangeOf,
  queryKey,
  groups,
}: {
  rangeOf: () => TimeRange;
  queryKey: string;
  groups: ModelStats[];
}) {
  const [selected, setSelected] = useState(0);
  const groupId = groups.some((g) => g.groupId === selected) && selected > 0 ? selected : undefined;
  const stats = useResource(
    () => api.cacheStats(rangeOf(), groupId),
    [queryKey, groupId],
    ['calls.changed', 'reconnected'],
    30000,
  );
  const rows = stats.data ?? [];
  const sum = (k: Exclude<keyof CacheRow, 'upstreamName' | 'upstreamModel'>) => rows.reduce((n, r) => n + r[k], 0);
  const requests = sum('requests');
  const covered = sum('covered');
  // 个别成员的读取量超过输入时，不能用其他成员的输入抵消异常。
  const input = rows.some(inconsistent) ? null : sum('coveredInput');
  const read = covered ? sum('read') : null;
  const writesReported = sum('writesReported');
  const metrics: [string, ReactNode][] = [
    ['缓存 Token 命中率', input == null || read == null ? '—' : fmtPercent(read, input)],
    ['缓存读取', <CacheCount value={read} />],
    ['缓存未命中', <CacheMiss input={input} read={read} />],
    ['缓存写入', <CacheCount value={writesReported ? sum('written') : null} />],
    ['会话粘滞率', fmtPercent(sum('reused'), sum('bound'))],
    ['读取统计覆盖率', fmtPercent(covered, requests)],
  ];
  return (
    <Card
      size="small"
      style={{ marginTop: 16 }}
      title="缓存分析"
      extra={
        <Select
          aria-label="缓存分析范围"
          value={groupId ?? 0}
          style={{ width: 160 }}
          onChange={setSelected}
          options={[
            { value: 0, label: '全部 Token组' },
            ...groups.filter((g) => g.groupId > 0).map((g) => ({ value: g.groupId, label: g.modelName })),
          ]}
        />
      }
    >
      {stats.error ? (
        <Space>
          <Typography.Text type="danger">无法读取缓存统计 · {stats.error}</Typography.Text>
          <Button onClick={stats.refresh}>重试</Button>
        </Space>
      ) : (
        <>
          {requests > 0 && (
            <Row gutter={[16, 12]} style={{ marginBottom: 16 }}>
              {metrics.map(([title, value]) => (
                <Col xs={12} md={8} xl={4} key={title}>
                  <Statistic
                    title={title}
                    formatter={() => value}
                    valueStyle={{ fontSize: 20, fontVariantNumeric: 'tabular-nums' }}
                  />
                </Col>
              ))}
            </Row>
          )}
          <Table<CacheRow>
            size="small"
            loading={stats.loading}
            dataSource={rows}
            columns={columns}
            rowKey={(r) => r.upstreamId + ':' + r.upstreamModel}
            scroll={{ x: 960 }}
            pagination={rows.length > 8 ? { pageSize: 8, showSizeChanger: false } : false}
            locale={{
              emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="此时段没有成功的推理请求" />,
            }}
          />
          {requests > 0 && (
            <Typography.Paragraph type="secondary" style={{ margin: '10px 0 0', fontSize: 12 }}>
              仅统计成功请求的最终成员。共 {fmtNumber(requests)} 次，{fmtNumber(covered)} 次上报读取量，
              {fmtNumber(writesReported)} 次上报写入量。K 表示千，M 表示百万。
              <br />
              命中率和未命中量只统计上报读取量的请求。未命中量为输入减去读取，不能用来推算写入量。会话粘滞率表示已有绑定的请求中复用原模型的比例。
            </Typography.Paragraph>
          )}
        </>
      )}
    </Card>
  );
}
