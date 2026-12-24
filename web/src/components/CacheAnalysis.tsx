import { Button, Card, Col, Empty, Row, Select, Space, Statistic, Table, Typography } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useState } from 'react';
import { api } from '../api';
import type { CacheRow, ModelStats, TimeRange } from '../api/types';
import { useResource } from '../hooks/useResource';
import { fmtNumber, fmtPercent, fmtTokens } from '../lib/format';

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
  { title: '统计覆盖率', key: 'coverage', align: 'right', render: (_, r) => fmtPercent(r.covered, r.requests) },
  {
    title: 'Token 命中率',
    key: 'rate',
    align: 'right',
    render: (_, r) => <strong>{fmtPercent(r.read, r.coveredInput)}</strong>,
  },
  { title: '请求命中率', key: 'hits', align: 'right', render: (_, r) => fmtPercent(r.hits, r.covered) },
  { title: '缓存读取', key: 'read', align: 'right', render: (_, r) => (r.covered ? fmtNumber(r.read) : '—') },
  {
    title: '缓存写入',
    key: 'written',
    align: 'right',
    render: (_, r) => (r.writesReported ? fmtNumber(r.written) : '—'),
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
  const metrics = [
    ['缓存 Token 命中率', fmtPercent(sum('read'), sum('coveredInput'))],
    [
      '缓存读取 / 写入',
      [sum('covered') ? fmtTokens(sum('read')) : '—', sum('writesReported') ? fmtTokens(sum('written')) : '—'].join(
        ' / ',
      ),
    ],
    ['会话粘滞率', fmtPercent(sum('reused'), sum('bound'))],
    ['读取统计覆盖率', fmtPercent(sum('covered'), sum('requests'))],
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
          <Row gutter={[16, 12]} style={{ marginBottom: 16 }}>
            {metrics.map(([title, value]) => (
              <Col xs={12} lg={6} key={title}>
                <Statistic
                  title={title}
                  value={value}
                  valueStyle={{ fontSize: 20, fontVariantNumeric: 'tabular-nums' }}
                />
              </Col>
            ))}
          </Row>
          <Table<CacheRow>
            size="small"
            loading={stats.loading}
            dataSource={rows}
            columns={columns}
            rowKey={(r) => r.upstreamId + ':' + r.upstreamModel}
            scroll={{ x: 1000 }}
            pagination={rows.length > 8 ? { pageSize: 8, showSizeChanger: false } : false}
            locale={{
              emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="此时段没有成功的推理请求" />,
            }}
          />
          <Typography.Paragraph type="secondary" style={{ margin: '10px 0 0', fontSize: 12 }}>
            仅统计成功请求的最终成员。{fmtNumber(sum('covered'))} / {fmtNumber(sum('requests'))} 次报告了缓存读取量，
            {fmtNumber(sum('writesReported'))} 次报告了写入量。未报告的数据用 —
            表示，命中率只按已报告样本计算。会话粘滞率表示已有绑定的请求中复用原模型的比例。
          </Typography.Paragraph>
        </>
      )}
    </Card>
  );
}
