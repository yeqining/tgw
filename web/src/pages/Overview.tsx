// 总览：总体指标、上游状态、按 Token组 与按上游的调用情况及趋势（规格 FR-040、FR-051）。

import { Alert, Button, Card, Col, Empty, Row, Segmented, Space, Statistic, Table, Tag, Typography } from 'antd';
import {
  ArrowRightOutlined,
  CheckCircleFilled,
  CheckSquareOutlined,
  CloseCircleOutlined,
  ExclamationCircleOutlined,
  FileSearchOutlined,
  HourglassOutlined,
  QuestionCircleOutlined,
} from '@ant-design/icons';
import type { ColumnsType } from 'antd/es/table';
import { useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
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

const upstreamColumns = (kind: RangeKind): ColumnsType<UpstreamRow> => [
  {
    title: '上游',
    dataIndex: 'upstreamName',
    key: 'upstreamName',
    render: (_, row) => {
      const label = row.upstreamName.trim() || '(未知上游)';
      return row.upstreamId > 0 ? (
        <Link to={logsLink(kind, { upstreamId: String(row.upstreamId) })}>{label}</Link>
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

function logsLink(kind: RangeKind, extra: Record<string, string> = {}) {
  const params = new URLSearchParams(extra);
  if (kind !== '24h') params.set('range', kind);
  return params.size ? '/calls?' + params.toString() : '/calls';
}

function ConnectGuide() {
  const [expanded, setExpanded] = useState(false);
  const setup = useResource(
    async () => {
      const [upstreams, groups, keys, agents] = await Promise.all([
        api.listUpstreams(),
        api.listGroups(),
        api.listKeys(),
        api.list(),
      ]);
      const groupsInUse = new Set(groups.filter((g) => g.members.length > 0).map((g) => g.id));
      const keyReady = keys.some(
        (k) =>
          k.status === 'active' &&
          (k.expiresAt === null || k.expiresAt > Date.now()) &&
          k.groups.some((g) => groupsInUse.has(g.id)),
      );
      const agentReady = agents.some(
        (a) => a.enabled && a.main && groupsInUse.has(a.main.groupId) && a.key?.status === 'active',
      );
      return {
        upstream: upstreams.length > 0,
        group: groupsInUse.size > 0,
        ready: keyReady || agentReady,
        agentReady,
        keyReady,
      };
    },
    [],
    ['config.changed', 'reconnected'],
    60000,
  );
  const status = setup.data;
  if (setup.error)
    return (
      <Alert
        type="warning"
        message="无法读取接入进度"
        description={setup.error}
        action={<Button onClick={setup.refresh}>重新读取</Button>}
      />
    );
  if (!status) return null;
  if (status.ready && !expanded)
    return (
      <Button
        className="show-guide"
        type="link"
        icon={<QuestionCircleOutlined aria-hidden />}
        onClick={() => setExpanded(true)}
      >
        查看接入指引
      </Button>
    );
  const steps = [
    { to: '/upstreams', title: '新增上游', ready: status.upstream, description: '登记接口、凭据和模型' },
    { to: '/groups', title: '创建 Token组并加入成员', ready: status.group, description: '为一组模型指定统一名称' },
    {
      to: '/agents',
      title: '扫描并启用本机 agent',
      ready: status.agentReady,
      description: '由 TGW 调度任务并管理接入凭据',
    },
  ];
  return (
    <Card
      className="setup-guide"
      size="small"
      title="开始使用：接入 agent 之前要完成的步骤"
      extra={
        status.ready ? (
          <Button type="link" size="small" onClick={() => setExpanded(false)}>
            收起指引
          </Button>
        ) : (
          <span className="guide-progress">已配置 {Number(status.upstream) + Number(status.group)} / 3</span>
        )
      }
    >
      <ol className="setup-list">
        {steps.map((s, i) => (
          <li key={s.to}>
            <span className={'step-index' + (s.ready ? ' complete' : '')}>
              {s.ready ? <CheckCircleFilled aria-label="已配置" /> : i + 1}
            </span>
            <div>
              {i < 2 ? (
                <>
                  <Link to={s.to}>{s.title}</Link>
                  <p>{s.description}</p>
                </>
              ) : (
                <>
                  <Link to={s.to}>{s.title}</Link>
                  <p>{s.description}</p>
                  <p className="external-option">
                    {status.keyReady ? (
                      '已有可用 Key，按示例'
                    ) : (
                      <>
                        外部客户端可<Link to="/keys">创建对外 Key</Link>，再按示例
                      </>
                    )}
                    <Link to="/keys">把 agent 指向网关</Link>。
                  </p>
                </>
              )}
            </div>
          </li>
        ))}
      </ol>
    </Card>
  );
}

const queues = [
  { label: '待我确认', filter: { acceptance: 'reviewing' }, icon: <FileSearchOutlined /> },
  { label: '未通过与异常', filter: { acceptance: 'issues' }, icon: <ExclamationCircleOutlined /> },
  { label: '等待前置', filter: { acceptance: 'blocked' }, icon: <HourglassOutlined /> },
  { label: '执行失败', filter: { state: 'failed' }, icon: <CloseCircleOutlined /> },
] as const;

function QueueLinks() {
  const tasks = useResource(
    () =>
      Promise.all(queues.map(({ filter }) => api.listTasks({ ...filter, pageSize: 1 }).then((result) => result.total))),
    [],
    ['tasks.changed', 'reconnected'],
  );
  return (
    <div className="queue-links">
      {queues.map(({ label, filter, icon }, i) => (
        <Link to={'/tasks?' + new URLSearchParams(filter)} key={label}>
          <span aria-hidden>{icon}</span>
          {label}
          <strong>{tasks.data?.[i] ?? '—'}</strong>
          <ArrowRightOutlined aria-hidden />
        </Link>
      ))}
      {tasks.error && (
        <Button size="small" onClick={tasks.refresh}>
          重新读取任务数
        </Button>
      )}
    </div>
  );
}

export default function Overview() {
  const [params, setParams] = useSearchParams();
  const range = params.get('range');
  const kind: RangeKind = range === '1h' || range === '7d' ? range : '24h';
  const overview = useResource(
    () => api.overview(rangeFromKind(kind)),
    [kind],
    ['calls.changed', 'runtime.changed', 'config.changed', 'reconnected'],
    30000,
  );
  const series = useResource(
    () => api.series({ ...rangeFromKind(kind), bucket: kind === '7d' ? 'day' : 'hour' }),
    [kind],
    ['calls.changed', 'reconnected'],
    30000,
  );
  const data = overview.data;
  const totals = data?.totals;
  return (
    <div className="overview-page">
      <PageTitle
        title="总览"
        hint="查看网关流量、上游健康状况与当前任务待办。"
        extra={
          <Segmented
            value={kind}
            options={RANGE_KINDS.map((k) => ({ value: k, label: RANGE_LABELS[k] }))}
            onChange={(value) => setParams(value === '24h' ? {} : { range: String(value) }, { replace: true })}
          />
        }
      />
      <ConnectGuide />

      {overview.error && (
        <Alert
          type="error"
          showIcon
          message="无法读取总览"
          description={overview.error}
          action={<Button onClick={overview.refresh}>重试</Button>}
          style={{ marginBottom: 16 }}
        />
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

      <div className="metrics">
        <section>
          <Statistic title="请求总数" value={totals?.requests ?? '—'} />
          <Link to={logsLink(kind)}>
            全部调用 <ArrowRightOutlined aria-hidden />
          </Link>
        </section>
        <section>
          <Statistic
            title="成功率"
            value={totals ? fmtPercent(totals.success, totals.success + totals.failed + totals.unavailable) : '—'}
          />
          {totals && (
            <span>
              成功 {fmtNumber(totals.success)} · 失败 {fmtNumber(totals.failed + totals.unavailable)}
            </span>
          )}
        </section>
        <section>
          <Statistic title="切换次数" value={totals?.switched ?? '—'} />
          <Link to={logsLink(kind, { switched: '1' })}>
            查看切换 <ArrowRightOutlined aria-hidden />
          </Link>
        </section>
        <section>
          <Statistic title="被阈值拒绝" value={totals?.rejectedThreshold ?? '—'} />
          <Link to={logsLink(kind, { outcome: 'rejected_threshold' })}>
            查看拒绝 <ArrowRightOutlined aria-hidden />
          </Link>
        </section>
        <section>
          <Statistic
            title="token 用量"
            value={totals ? `${fmtTokens(totals.inputTokens)} / ${fmtTokens(totals.outputTokens)}` : '—'}
          />
          <span>输入 / 输出</span>
        </section>
      </div>

      <Row gutter={[16, 16]}>
        <Col xs={24} lg={16}>
          <Card
            size="small"
            className="traffic"
            title="调用趋势"
            extra={
              <span className="range-note">
                {fmtTime(data?.range.from)} 至 {fmtTime(data?.range.to)}
              </span>
            }
          >
            {series.error ? (
              <Alert
                type="error"
                message="无法读取趋势"
                description={series.error}
                action={<Button onClick={series.refresh}>重试</Button>}
              />
            ) : (
              <TrendChart data={series.data} height={238} />
            )}
            {totals && (
              <div className="traffic-links">
                <Link to={logsLink(kind, { outcome: 'rejected_auth' })}>鉴权失败 {fmtNumber(totals.rejectedAuth)}</Link>
                <Link to={logsLink(kind, { outcome: 'cancelled' })}>调用方取消 {fmtNumber(totals.cancelled)}</Link>
              </div>
            )}
          </Card>
        </Col>
        <Col xs={24} lg={8}>
          <div className="overview-side">
            <Card size="small" title="上游状态" extra={<Link to="/upstreams">管理上游</Link>}>
              <div className="health-stats">
                <Statistic title="在架" value={data?.upstreams.serving ?? '—'} valueStyle={{ color: '#07816b' }} />
                {/* 部分可用：有模型下架、也有模型在架，可用的模型照常承接调用（规格 FR-013）。 */}
                <Statistic
                  title="部分可用"
                  value={data?.upstreams.partial ?? '—'}
                  valueStyle={{ color: data?.upstreams.partial ? '#d48806' : undefined }}
                />
                <Statistic
                  title="下架"
                  value={data?.upstreams.ejected ?? '—'}
                  valueStyle={{ color: data?.upstreams.ejected ? '#c13d42' : undefined }}
                />
                <Statistic title="人工下架" value={data?.upstreams.pinnedOff ?? '—'} />
              </div>
            </Card>
            <Card
              size="small"
              className="queue-panel"
              title={
                <>
                  <CheckSquareOutlined aria-hidden /> 任务待办
                </>
              }
              extra={<Link to="/tasks">任务看板</Link>}
            >
              <QueueLinks />
            </Card>
          </div>
        </Col>
      </Row>

      <Card
        size="small"
        title="按 Token组 的调用情况"
        style={{ marginTop: 16 }}
        extra={<Link to={logsLink(kind)}>查看调用日志</Link>}
      >
        <Table<ModelRow>
          rowKey={(row) => `${row.groupId}:${row.modelName}`}
          size="small"
          columns={COLUMNS}
          scroll={{ x: 760 }}
          dataSource={(data?.models ?? []).map((m) => ({ ...m, key: `${m.groupId}:${m.modelName}` }))}
          loading={overview.loading}
          pagination={false}
          locale={{ emptyText: <Empty description="这段时间没有调用" /> }}
        />
      </Card>

      <Card size="small" title="按上游的调用情况" style={{ marginTop: 16 }} extra={<Link to="/events">查看事件</Link>}>
        <Table<UpstreamRow>
          rowKey={(row) => `${row.upstreamId}:${row.upstreamName}`}
          size="small"
          columns={upstreamColumns(kind)}
          scroll={{ x: 760 }}
          dataSource={(data?.upstreamStats ?? []).map((u) => ({ ...u, key: `${u.upstreamId}:${u.upstreamName}` }))}
          loading={overview.loading}
          pagination={false}
          locale={{ emptyText: <Empty description="这段时间没有发往上游的调用" /> }}
        />
      </Card>
    </div>
  );
}
