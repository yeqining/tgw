// 总览：总体指标、上游状态、按 Token组 与按上游的调用情况及趋势（规格 FR-040、FR-051）。

import { Alert, Card, Col, Empty, Row, Segmented, Space, Statistic, Table, Tag, Typography } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useState } from 'react';
import { Link } from 'react-router-dom';
import { api, RANGE_KINDS, RANGE_LABELS, rangeFromKind } from '../api';
import type { RangeKind } from '../api';
import type { ModelStats, UpstreamStats } from '../api/types';
import { PageTitle } from '../components/PageTitle';
import { TrendChart } from '../components/TrendChart';
import { useResource } from '../hooks/useResource';
import { fmtDuration, fmtNumber, fmtPercent, fmtTime, fmtTokens } from '../lib/format';

type ModelRow = ModelStats & { key: string };
type UpstreamRow = UpstreamStats & { key: string };

const COLUMNS: ColumnsType<ModelRow> = [
  {
    title: 'Token组',
    dataIndex: 'modelName',
    key: 'modelName',
    render: (_, row) => {
      const label = row.modelName.trim() || '(未指定模型)';
      return row.groupId > 0 ? (
        <Link to={`/groups/${row.groupId}`}>{label}</Link>
      ) : (
        <Typography.Text type="secondary">{label}</Typography.Text>
      );
    },
  },
  { title: '请求数', dataIndex: 'requests', key: 'requests', align: 'right', render: fmtNumber },
  { title: '成功数', dataIndex: 'success', key: 'success', align: 'right', render: fmtNumber },
  { title: '失败数', dataIndex: 'failed', key: 'failed', align: 'right', render: fmtNumber },
  {
    title: '成功率',
    key: 'rate',
    align: 'right',
    render: (_, row) => fmtPercent(row.success, row.success + row.failed),
  },
  { title: '切换次数', dataIndex: 'switched', key: 'switched', align: 'right', render: fmtNumber },
  { title: '输入 token', dataIndex: 'inputTokens', key: 'inputTokens', align: 'right', render: fmtTokens },
  { title: '输出 token', dataIndex: 'outputTokens', key: 'outputTokens', align: 'right', render: fmtTokens },
];

const UPSTREAM_COLUMNS: ColumnsType<UpstreamRow> = [
  {
    title: '上游',
    dataIndex: 'upstreamName',
    key: 'upstreamName',
    render: (_, row) => {
      const label = row.upstreamName.trim() || '(未知上游)';
      return row.upstreamId > 0 ? (
        <Link to={`/calls?upstreamId=${row.upstreamId}`}>{label}</Link>
      ) : (
        <Typography.Text type="secondary">{label}</Typography.Text>
      );
    },
  },
  { title: '请求数', dataIndex: 'requests', key: 'requests', align: 'right', render: fmtNumber },
  { title: '成功数', dataIndex: 'success', key: 'success', align: 'right', render: fmtNumber },
  { title: '失败数', dataIndex: 'failed', key: 'failed', align: 'right', render: fmtNumber },
  {
    title: '成功率',
    key: 'rate',
    align: 'right',
    render: (_, row) => fmtPercent(row.success, row.success + row.failed),
  },
  {
    title: '平均耗时',
    dataIndex: 'avgDurationMs',
    key: 'avgDurationMs',
    align: 'right',
    render: fmtDuration,
  },
  { title: '输入 token', dataIndex: 'inputTokens', key: 'inputTokens', align: 'right', render: fmtTokens },
  { title: '输出 token', dataIndex: 'outputTokens', key: 'outputTokens', align: 'right', render: fmtTokens },
];

const STEPS = [
  { title: '新增上游', to: '/upstreams', text: '登记各家厂商的接口地址、Key 与它能提供的模型。' },
  {
    title: '创建 Token组并加入成员',
    to: '/groups',
    text: '把属性相近的上游放进同一个 Token组，调用方只用一个模型名。',
  },
  { title: '创建对外 Key', to: '/keys', text: '网关签发给 agent 使用的 Key，可以设置调用次数的阈值。' },
  { title: '把 agent 指向网关', to: '/keys', text: '对外 Key 的页面里有 Claude Code 与 OpenAI 兼容客户端的配置示例。' },
];

export default function Overview() {
  const [kind, setKind] = useState<RangeKind>('24h');
  const range = rangeFromKind(kind);
  const overview = useResource(() => api.overview(range), [kind]);
  const series = useResource(() => api.series({ ...range, bucket: kind === '7d' ? 'day' : 'hour' }), [kind]);
  const upstreams = useResource(() => api.listUpstreams(), []);
  const keys = useResource(() => api.listKeys(), []);

  const data = overview.data;
  const totals = data?.totals;
  const firstRun =
    upstreams.data !== null && keys.data !== null && upstreams.data.length === 0 && keys.data.length === 0;

  return (
    <div>
      <PageTitle
        title="总览"
        hint="最近一段时间网关的调用情况。状态与统计会在变化后自动刷新。"
        extra={
          <Segmented
            value={kind}
            options={RANGE_KINDS.map((k) => ({ value: k, label: RANGE_LABELS[k] }))}
            onChange={(value) => setKind(value as RangeKind)}
          />
        }
      />

      {firstRun && (
        <Card style={{ marginBottom: 16 }} title="开始使用：接入 agent 之前要完成的步骤">
          <ol style={{ margin: 0, paddingLeft: 20 }}>
            {STEPS.map((step) => (
              <li key={step.title} style={{ marginBottom: 8 }}>
                <Link to={step.to}>{step.title}</Link>：{step.text}
              </li>
            ))}
          </ol>
        </Card>
      )}

      {overview.error && (
        <Alert type="error" showIcon message="无法读取总览" description={overview.error} style={{ marginBottom: 16 }} />
      )}

      {data && data.needsManual.length > 0 && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message="有上游需要人工处理"
          description={
            <Space wrap>
              {data.needsManual.map((u) => (
                <Link key={u.id} to="/upstreams">
                  <Tag color="red">{u.name}</Tag>
                </Link>
              ))}
              <Typography.Text type="secondary">凭据失效或模型不存在，不会自动恢复。</Typography.Text>
            </Space>
          }
        />
      )}

      <Row gutter={[16, 16]}>
        <Col xs={12} md={6} xl={4}>
          <Card size="small">
            <Statistic title="请求总数" value={totals?.requests ?? 0} />
          </Card>
        </Col>
        <Col xs={12} md={6} xl={4}>
          <Card size="small">
            <Statistic
              title="成功率"
              value={totals ? fmtPercent(totals.success, totals.success + totals.failed + totals.unavailable) : '—'}
            />
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              成功 {fmtNumber(totals?.success)} · 失败 {fmtNumber((totals?.failed ?? 0) + (totals?.unavailable ?? 0))}
            </Typography.Text>
          </Card>
        </Col>
        <Col xs={12} md={6} xl={4}>
          <Card size="small">
            <Statistic title="切换次数" value={totals?.switched ?? 0} />
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              上游失效后改投其他成员的调用
            </Typography.Text>
          </Card>
        </Col>
        <Col xs={12} md={6} xl={4}>
          <Card size="small">
            <Statistic title="被阈值拒绝" value={totals?.rejectedThreshold ?? 0} />
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              鉴权失败 {fmtNumber(totals?.rejectedAuth)} · 调用方取消 {fmtNumber(totals?.cancelled)}
            </Typography.Text>
          </Card>
        </Col>
        <Col xs={24} md={12} xl={8}>
          <Card size="small">
            <Statistic
              title="token 用量"
              value={totals ? `${fmtTokens(totals.inputTokens)} / ${fmtTokens(totals.outputTokens)}` : '—'}
            />
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              输入 / 输出
            </Typography.Text>
          </Card>
        </Col>
      </Row>

      <Row gutter={[16, 16]} style={{ marginTop: 16 }}>
        <Col xs={24} lg={16}>
          <Card size="small" title="调用趋势">
            <TrendChart data={series.data} />
          </Card>
        </Col>
        <Col xs={24} lg={8}>
          <Card size="small" title="上游状态">
            <Space size="large" wrap>
              <Statistic title="在架" value={data?.upstreams.serving ?? 0} valueStyle={{ color: '#389e0b' }} />
              <Statistic title="下架" value={data?.upstreams.ejected ?? 0} valueStyle={{ color: '#cf1322' }} />
              <Statistic title="人工下架" value={data?.upstreams.pinnedOff ?? 0} />
            </Space>
            <Typography.Paragraph type="secondary" style={{ marginTop: 12, marginBottom: 0, fontSize: 12 }}>
              统计区间：{fmtTime(data?.range.from)} 至 {fmtTime(data?.range.to)}
            </Typography.Paragraph>
          </Card>
        </Col>
      </Row>

      <Card
        size="small"
        title="按 Token组 的调用情况"
        style={{ marginTop: 16 }}
        extra={<Link to="/calls">查看调用日志</Link>}
      >
        <Table<ModelRow>
          rowKey={(row) => `${row.groupId}:${row.modelName}`}
          size="small"
          columns={COLUMNS}
          dataSource={(data?.models ?? []).map((m) => ({ ...m, key: `${m.groupId}:${m.modelName}` }))}
          loading={overview.loading}
          pagination={false}
          locale={{ emptyText: <Empty description="这段时间没有调用" /> }}
        />
      </Card>

      <Card
        size="small"
        title="按上游的调用情况"
        style={{ marginTop: 16 }}
        extra={<Link to="/upstreams">管理上游</Link>}
      >
        <Table<UpstreamRow>
          rowKey={(row) => `${row.upstreamId}:${row.upstreamName}`}
          size="small"
          columns={UPSTREAM_COLUMNS}
          dataSource={(data?.upstreamStats ?? []).map((u) => ({ ...u, key: `${u.upstreamId}:${u.upstreamName}` }))}
          loading={overview.loading}
          pagination={false}
          locale={{ emptyText: <Empty description="这段时间没有发往上游的调用" /> }}
        />
      </Card>
    </div>
  );
}
