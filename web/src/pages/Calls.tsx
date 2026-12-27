// 调用日志：每一次调用（含被拒绝的与探测）的记录、筛选与明细（规格 FR-045、FR-052、FR-053）。
//
// 筛选条件保存在地址栏里，其他页面可以带着条件链接过来，例如 /calls?keyId=3、/calls?groupId=5。

import { Button, Checkbox, Descriptions, Drawer, Empty, Input, Select, Space, Table, Tag, Typography } from 'antd';
import type { DescriptionsProps } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useState } from 'react';
import { api, RANGE_KINDS, RANGE_LABELS, rangeFromKind } from '../api';
import type { RangeKind } from '../api';
import type { Attempt, Call, CallListQuery, CallOutcome, Charge } from '../api/types';
import { CopyButton } from '../components/KeyConnectInfo';
import { PageTitle } from '../components/PageTitle';
import { CacheCount, CacheMiss, TokenCount, TokenPair } from '../components/TokenCount';
import { useResource } from '../hooks/useResource';
import { useUrlState } from '../hooks/useUrlState';
import { fmtDuration, fmtMinute, fmtNumber, fmtTime } from '../lib/format';
import { routeLabel, strategyLabels } from '../lib/routing';
import { parseCustomRange } from '../lib/timeRange';
import {
  ATTEMPT_COLOR,
  ATTEMPT_LABEL,
  INBOUND_PROTOCOL_LABEL,
  INBOUND_PROTOCOL_SHORT,
  OUTCOME_COLOR,
  OUTCOME_LABEL,
  OUTCOME_OPTIONS,
} from '../lib/labels';

type Range = RangeKind | 'all' | 'custom';

const RANGE_OPTIONS = [
  { value: 'all', label: '全部时间' },
  ...RANGE_KINDS.map((k) => ({ value: k, label: RANGE_LABELS[k] })),
];

const PROBE_OPTIONS = [
  { value: 'only', label: '只看探测' },
  { value: 'exclude', label: '不含探测' },
];

const PAGE_SIZE = 20;

/** 时间范围随当前时刻滑动，没有新调用时也要定时重新读取。 */
const REFRESH_MS = 30_000;

interface Filters {
  range: Range;
  from?: number;
  to?: number;
  taskRunId?: string;
  /** 工作台归属筛选（008 T714）：任务、轮次与会话；轮次保留原始输入，提交接口时再转成正整数。 */
  workbenchTask?: string;
  workbenchRound?: string;
  workbenchSession?: string;
  keyId?: number;
  groupId?: number;
  upstreamId?: number;
  outcome?: CallOutcome;
  switched?: boolean;
  probe?: 'only' | 'exclude';
  page: number;
}

const optionalId = (value: number | undefined) => (value === undefined ? undefined : String(value));

/** 工作台轮次：只有正整数才作为筛选条件发给接口（输入过程中的空串或半截内容不报错）。 */
function parseRound(value: string | undefined): number | undefined {
  const text = value?.trim();
  if (!text || !/^\d+$/.test(text)) return undefined;
  const n = Number(text);
  return Number.isInteger(n) && n > 0 ? n : undefined;
}

function readFilters(params: URLSearchParams): Filters {
  const id = (key: string) => {
    const n = Number(params.get(key));
    return Number.isInteger(n) && n > 0 ? n : undefined;
  };
  const range = params.get('range');
  const custom = parseCustomRange(params);
  const outcome = params.get('outcome') ?? '';
  const probe = params.get('probe');
  return {
    range: custom ? 'custom' : range === '1h' || range === '24h' || range === '7d' || range === 'all' ? range : '24h',
    from: custom?.from,
    to: custom?.to,
    taskRunId: params.get('taskRunId')?.trim() || undefined,
    workbenchTask: params.get('workbenchTask')?.trim() || undefined,
    workbenchRound: params.get('workbenchRound')?.trim() || undefined,
    workbenchSession: params.get('workbenchSession')?.trim() || undefined,
    keyId: id('keyId'),
    groupId: id('groupId'),
    upstreamId: id('upstreamId'),
    outcome: outcome in OUTCOME_LABEL ? (outcome as CallOutcome) : undefined,
    switched: params.get('switched') === '1' ? true : undefined,
    probe: probe === 'only' || probe === 'exclude' ? probe : undefined,
    page: id('page') ?? 1,
  };
}

function toConditions(f: Filters): Record<string, string | undefined> {
  return {
    range: f.range === '24h' || f.range === 'custom' ? undefined : f.range,
    from: f.range === 'custom' && f.from !== undefined ? String(f.from) : undefined,
    to: f.range === 'custom' && f.to !== undefined ? String(f.to) : undefined,
    taskRunId: f.taskRunId,
    workbenchTask: f.workbenchTask,
    workbenchRound: f.workbenchRound,
    workbenchSession: f.workbenchSession,
    keyId: optionalId(f.keyId),
    groupId: optionalId(f.groupId),
    upstreamId: optionalId(f.upstreamId),
    outcome: f.outcome,
    switched: f.switched ? '1' : undefined,
    probe: f.probe,
    page: f.page > 1 ? String(f.page) : undefined,
  };
}

function queryOf(f: Filters): CallListQuery {
  return {
    from: f.range === 'all' ? undefined : f.range === 'custom' ? f.from : rangeFromKind(f.range).from,
    to: f.range === 'custom' ? f.to : undefined,
    taskRunId: f.taskRunId,
    workbenchTask: f.workbenchTask,
    workbenchRound: parseRound(f.workbenchRound),
    workbenchSession: f.workbenchSession,
    keyId: f.keyId,
    groupId: f.groupId,
    upstreamId: f.upstreamId,
    outcome: f.outcome,
    switched: f.switched,
    probe: f.probe === 'only' ? true : f.probe === 'exclude' ? false : undefined,
    page: f.page,
    pageSize: PAGE_SIZE,
  };
}

function outcomeTag(outcome: string) {
  return <Tag color={OUTCOME_COLOR[outcome] ?? 'default'}>{OUTCOME_LABEL[outcome as CallOutcome] ?? outcome}</Tag>;
}

/** 每次尝试一行：结果、成员、状态码与耗时（规格 FR-045）。 */
function AttemptLines({ attempts, probe }: { attempts: Attempt[] | undefined; probe: boolean }) {
  if (!attempts || attempts.length === 0) {
    return (
      <Typography.Text type="secondary">
        {probe ? '探测没有真正发出（上游的阈值已达到上限）' : '没有发起尝试（请求在网关内被拒绝或取消）'}
      </Typography.Text>
    );
  }
  return (
    <Space direction="vertical" size={2}>
      {attempts.map((a) => (
        <div key={a.seq}>
          <Tag color={ATTEMPT_COLOR[a.outcome] ?? 'default'} style={{ marginRight: 6 }}>
            {ATTEMPT_LABEL[a.outcome] ?? a.outcome}
          </Tag>
          {a.upstreamName}
          {a.upstreamModel && (
            <Typography.Text type="secondary" style={{ fontSize: 12, marginLeft: 4 }}>
              {a.upstreamModel}
            </Typography.Text>
          )}
          <Typography.Text type="secondary" style={{ fontSize: 12, marginLeft: 6 }}>
            {a.httpStatus !== null ? `HTTP ${a.httpStatus} · ` : ''}
            {fmtDuration(a.finishedAt - a.startedAt)}
          </Typography.Text>
          {a.errorHint && (
            <div>
              <Typography.Text type="danger" style={{ fontSize: 12, wordBreak: 'break-all' }}>
                {a.errorHint}
              </Typography.Text>
            </div>
          )}
        </div>
      ))}
    </Space>
  );
}

const ATTEMPT_COLUMNS: ColumnsType<Attempt> = [
  { title: '#', dataIndex: 'seq', key: 'seq', width: 40 },
  {
    title: '成员 / 上游模型',
    key: 'member',
    render: (_, a) => (
      <span>
        {a.upstreamName}
        {a.upstreamModel && (
          <Typography.Text type="secondary" style={{ fontSize: 12, marginLeft: 4 }}>
            {a.upstreamModel}
          </Typography.Text>
        )}
      </span>
    ),
  },
  {
    title: '结果',
    key: 'outcome',
    render: (_, a) => <Tag color={ATTEMPT_COLOR[a.outcome] ?? 'default'}>{ATTEMPT_LABEL[a.outcome] ?? a.outcome}</Tag>,
  },
  { title: 'HTTP', dataIndex: 'httpStatus', key: 'httpStatus', render: (value: number | null) => value ?? '—' },
  { title: '首字节', dataIndex: 'firstByteMs', key: 'firstByteMs', render: fmtDuration },
  { title: '耗时', key: 'duration', render: (_, a) => fmtDuration(a.finishedAt - a.startedAt) },
  {
    title: 'Token（输入 / 输出）',
    key: 'tokens',
    render: (_, a) => <TokenPair usage={a} />,
  },
  {
    title: '选路 / 缓存读取 · 未命中 · 写入',
    key: 'cache',
    render: (_, a) => (
      <>
        {routeLabel(a.routingReason)}
        <br />
        <CacheCount value={a.cacheReadTokens} /> · <CacheMiss input={a.inputTokens} read={a.cacheReadTokens} /> ·{' '}
        <CacheCount value={a.cacheWriteTokens} />
      </>
    ),
  },
  {
    title: '错误摘要',
    dataIndex: 'errorHint',
    key: 'errorHint',
    render: (value: string) => (value ? <Typography.Text type="danger">{value}</Typography.Text> : '—'),
  },
];

const CHARGE_COLUMNS: ColumnsType<Charge> = [
  { title: '阈值', dataIndex: 'thresholdName', key: 'name' },
  { title: '扣减时间', dataIndex: 'chargedAt', key: 'chargedAt', render: fmtTime },
  {
    title: '退还',
    key: 'refund',
    render: (_, c) => (c.refundedAt === null ? '未退还' : `${fmtTime(c.refundedAt)} 已退还`),
  },
];

function CallDetail({ call }: { call: Call }) {
  const charges = call.charges ?? [];
  const items: DescriptionsProps['items'] = [
    {
      key: 'id',
      label: '请求标识',
      children: (
        <Space>
          <span className="mono">{call.requestId}</span>
          <CopyButton text={call.requestId} />
        </Space>
      ),
    },
    {
      key: 'time',
      label: '开始 / 结束',
      children: `${fmtTime(call.startedAt)} / ${fmtTime(call.finishedAt)}（${fmtDuration(call.finishedAt - call.startedAt)}）`,
    },
    { key: 'key', label: '对外 Key', children: call.isProbe ? '探测（不属于任何 Key）' : call.keyName || '—' },
    { key: 'model', label: '模型', children: call.modelName || '—' },
    {
      key: 'protocol',
      label: '入站协议',
      children: (
        <Space size={4} wrap>
          <span>{INBOUND_PROTOCOL_LABEL[call.inboundProtocol]}</span>
          {call.converted && <Tag color="blue">经过协议转换</Tag>}
        </Space>
      ),
    },
    {
      key: 'switch',
      label: '是否切换',
      children: call.switched ? <Tag color="purple">切换过其他成员</Tag> : '否',
    },
    {
      key: 'outcome',
      label: '结果',
      children: (
        <Space size={4} wrap>
          {outcomeTag(call.outcome)}
          {call.isProbe && <Tag color="geekblue">探测</Tag>}
          <Typography.Text type="secondary">HTTP {call.httpStatus}</Typography.Text>
        </Space>
      ),
    },
  ];
  if (call.routingStrategy)
    items.push(
      {
        key: 'strategy',
        label: '调度策略',
        children: strategyLabels[call.routingStrategy] + ' · ' + routeLabel(call.routingReason),
      },
      {
        key: 'session',
        label: '会话来源与摘要',
        children: (
          <Space wrap>
            {routeLabel(call.sessionSource)}
            <Typography.Text code>{call.sessionHash || '无绑定标识'}</Typography.Text>
            {call.affinityHit && <Tag color="green">复用原成员</Tag>}
            {call.affinityChanged && <Tag color="orange">已更换成员</Tag>}
          </Space>
        ),
      },
      { key: 'reason', label: '切换原因', children: routeLabel(call.switchReason) },
    );
  if (call.routingStrategy || call.cacheReadTokens != null || call.cacheWriteTokens != null)
    items.push({
      key: 'cache',
      label: '缓存 Token',
      children: (
        <span>
          读取 <CacheCount value={call.cacheReadTokens} /> · 未命中{' '}
          <CacheMiss input={call.inputTokens} read={call.cacheReadTokens} /> · 写入{' '}
          <CacheCount value={call.cacheWriteTokens} />
        </span>
      ),
    });
  if (call.workbenchTask || call.workbenchSession || call.workbenchRound != null) {
    items.push({
      key: 'workbench',
      label: '工作台归属',
      children: (
        <Space size={8} wrap>
          {call.workbenchTask && (
            <span>
              任务 <span className="mono">{call.workbenchTask}</span>
            </span>
          )}
          {call.workbenchRound != null && <span>轮次 {call.workbenchRound}</span>}
          {call.workbenchSession && (
            <span>
              会话 <span className="mono">{call.workbenchSession}</span>
            </span>
          )}
        </Space>
      ),
    });
  }
  if (call.errorCode) items.push({ key: 'code', label: '错误类别', children: call.errorCode });
  if (call.errorHint) {
    items.push({
      key: 'hint',
      label: '错误摘要',
      children: <Typography.Text style={{ wordBreak: 'break-all' }}>{call.errorHint}</Typography.Text>,
    });
  }
  items.push({
    key: 'tokens',
    label: 'Token 用量',
    children: (
      <span>
        <TokenCount value={call.inputTokens} /> 输入 / <TokenCount value={call.outputTokens} /> 输出
      </span>
    ),
  });

  return (
    <>
      <Descriptions size="small" column={1} items={items} />
      <Typography.Title level={5}>每次尝试</Typography.Title>
      <Table<Attempt>
        rowKey="seq"
        size="small"
        pagination={false}
        columns={ATTEMPT_COLUMNS}
        scroll={{ x: 1050 }}
        dataSource={call.attempts ?? []}
        locale={{ emptyText: '没有发起尝试' }}
      />
      <Typography.Title level={5}>阈值扣减</Typography.Title>
      {charges.length === 0 ? (
        <Typography.Text type="secondary">这次调用没有扣减任何阈值。</Typography.Text>
      ) : (
        <Table<Charge>
          rowKey="thresholdId"
          size="small"
          pagination={false}
          columns={CHARGE_COLUMNS}
          dataSource={charges}
        />
      )}
      <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginTop: 16 }}>
        调用记录不保存请求与响应的正文，也不包含任何凭据明文。因组内没有可用成员而失败的调用，已扣减的额度会退还。
      </Typography.Paragraph>
    </>
  );
}

export default function Calls() {
  const { params, write, clear } = useUrlState();
  const queryKey = params.toString();
  const filters = readFilters(params);
  const keys = useResource(() => api.listKeys(), []);
  const groups = useResource(() => api.listGroups(), []);
  const upstreams = useResource(() => api.listUpstreams(), []);
  const list = useResource(
    () => api.listCalls(queryOf(filters)),
    [queryKey],
    ['calls.changed', 'reconnected'],
    REFRESH_MS,
  );
  const [selected, setSelected] = useState<string | null>(null);
  // 明细只比列表项多出阈值扣减；请求返回之前先用手头上的列表项显示。
  const detail = useResource(
    () => (selected === null ? Promise.resolve(null) : api.getCall(selected)),
    [selected],
    ['calls.changed', 'reconnected'],
  );

  const hasFilter =
    filters.range !== '24h' ||
    filters.taskRunId !== undefined ||
    filters.workbenchTask !== undefined ||
    filters.workbenchRound !== undefined ||
    filters.workbenchSession !== undefined ||
    filters.keyId !== undefined ||
    filters.groupId !== undefined ||
    filters.upstreamId !== undefined ||
    filters.outcome !== undefined ||
    filters.switched !== undefined ||
    filters.probe !== undefined;

  const rows = list.data?.items ?? [];
  const selectedRow = selected === null ? undefined : rows.find((c) => c.requestId === selected);
  const selectedCall = detail.data?.requestId === selected ? detail.data : (selectedRow ?? null);

  /** 改一个筛选条件：回到第一页，其余条件保持不变。 */
  const narrow = (patch: Partial<Filters>) => write(toConditions({ ...filters, ...patch, page: 1 }));

  const keyOptions = (keys.data ?? []).map((k) => ({ value: k.id, label: k.name }));
  const modelOptions = (groups.data ?? []).map((g) => ({ value: g.id, label: g.modelName }));
  const upstreamOptions = (upstreams.data ?? []).map((u) => ({ value: u.id, label: u.name }));

  const columns: ColumnsType<Call> = [
    {
      title: '时间 / 请求标识',
      key: 'time',
      width: 180,
      render: (_, row) => (
        <div>
          <div>{fmtTime(row.startedAt)}</div>
          <div className="mono">
            <button
              type="button"
              className="request-link"
              onClick={(event) => {
                event.stopPropagation();
                setSelected(row.requestId);
              }}
            >
              {row.requestId}
            </button>
          </div>
        </div>
      ),
    },
    {
      title: '结果',
      key: 'outcome',
      width: 120,
      render: (_, row) => (
        <Space size={4} wrap>
          {outcomeTag(row.outcome)}
          {row.isProbe && <Tag color="geekblue">探测</Tag>}
        </Space>
      ),
    },
    {
      title: 'Key / 模型',
      key: 'party',
      width: 170,
      render: (_, row) => (
        <div>
          <div>
            {row.keyId === null ? (
              <Typography.Text type="secondary">{row.isProbe ? '探测' : row.keyName || '—'}</Typography.Text>
            ) : (
              <Typography.Link
                onClick={(ev) => {
                  ev.stopPropagation();
                  narrow({ keyId: row.keyId ?? undefined });
                }}
              >
                {row.keyName || `#${row.keyId}`}
              </Typography.Link>
            )}
          </div>
          <div>
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              {row.modelName}
            </Typography.Text>
          </div>
        </div>
      ),
    },
    {
      title: '入站协议',
      key: 'protocol',
      width: 100,
      render: (_, row) => (
        <Space size={4} wrap>
          <span>{INBOUND_PROTOCOL_SHORT[row.inboundProtocol]}</span>
          {row.converted && <Tag color="blue">转换</Tag>}
        </Space>
      ),
    },
    {
      title: '工作台归属',
      key: 'workbench',
      width: 150,
      render: (_, row) => {
        if (!row.workbenchTask && !row.workbenchSession && row.workbenchRound == null) {
          return <Typography.Text type="secondary">—</Typography.Text>;
        }
        const task = row.workbenchTask ?? undefined;
        const session = row.workbenchSession ?? undefined;
        const round = row.workbenchRound != null ? String(row.workbenchRound) : undefined;
        return (
          <div>
            {task && (
              <div>
                <Typography.Link
                  onClick={(ev) => {
                    ev.stopPropagation();
                    narrow({ workbenchTask: task, workbenchRound: round });
                  }}
                >
                  {task}
                </Typography.Link>
                {round && (
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    {' '}
                    · 第 {round} 轮
                  </Typography.Text>
                )}
              </div>
            )}
            {round && !task && (
              <div>
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  第 {round} 轮
                </Typography.Text>
              </div>
            )}
            {session && (
              <div>
                <Typography.Link
                  onClick={(ev) => {
                    ev.stopPropagation();
                    narrow({ workbenchSession: session });
                  }}
                >
                  {session}
                </Typography.Link>
              </div>
            )}
          </div>
        );
      },
    },
    {
      title: '每次尝试',
      key: 'attempts',
      width: 310,
      render: (_, row) => (
        <div>
          {row.switched && (
            <Tag color="purple" style={{ marginBottom: 4 }}>
              切换过
            </Tag>
          )}
          <AttemptLines attempts={row.attempts} probe={row.isProbe} />
          {row.routingReason && (
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              {routeLabel(row.routingReason)}
              {row.affinityChanged ? ' · 更换成员' : ''}
              {row.switchReason ? ' · ' + routeLabel(row.switchReason) : ''}
              {row.cacheReadTokens != null && (
                <>
                  {' '}
                  · 缓存读取 <TokenCount value={row.cacheReadTokens} />
                </>
              )}
            </Typography.Text>
          )}
        </div>
      ),
    },
    {
      title: 'HTTP / 错误',
      key: 'status',
      width: 110,
      render: (_, row) =>
        row.httpStatus === 0 && !row.errorCode ? (
          <Typography.Text type="secondary">—</Typography.Text>
        ) : (
          <div>
            <div>{row.httpStatus || '—'}</div>
            {row.errorCode && (
              <div>
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  {row.errorCode}
                </Typography.Text>
              </div>
            )}
          </div>
        ),
    },
    {
      title: 'Token（输入 / 输出）',
      key: 'tokens',
      width: 150,
      align: 'right',
      render: (_, row) => <TokenPair usage={row} />,
    },
  ];

  return (
    <div>
      <PageTitle
        title="调用日志"
        hint="每一次调用（含被拒绝的与探测）的记录。点一行可以查看每次尝试与阈值扣减的明细。"
        extra={
          <Typography.Text type="secondary">
            共 {fmtNumber(list.data?.total)} 条{hasFilter ? '（已筛选）' : ''}
          </Typography.Text>
        }
      />
      <Space className="filters-bar" wrap>
        {filters.range === 'custom' && filters.from !== undefined && filters.to !== undefined && (
          <Tag
            color="blue"
            closable
            onClose={(event) => {
              event.preventDefault();
              narrow({ range: '24h' });
            }}
          >
            时间 {fmtMinute(filters.from)} 至 {fmtMinute(filters.to)}
          </Tag>
        )}
        {filters.taskRunId && (
          <Tag
            color="blue"
            closable
            onClose={(event) => {
              event.preventDefault();
              narrow({ taskRunId: undefined });
            }}
          >
            执行编号 {filters.taskRunId}
          </Tag>
        )}
        {filters.workbenchTask && (
          <Tag
            color="blue"
            closable
            onClose={(event) => {
              event.preventDefault();
              narrow({ workbenchTask: undefined });
            }}
          >
            工作台任务 {filters.workbenchTask}
          </Tag>
        )}
        {filters.workbenchRound && (
          <Tag
            color="blue"
            closable
            onClose={(event) => {
              event.preventDefault();
              narrow({ workbenchRound: undefined });
            }}
          >
            工作台轮次 {filters.workbenchRound}
          </Tag>
        )}
        {filters.workbenchSession && (
          <Tag
            color="blue"
            closable
            onClose={(event) => {
              event.preventDefault();
              narrow({ workbenchSession: undefined });
            }}
          >
            工作台会话 {filters.workbenchSession}
          </Tag>
        )}
        <Select
          aria-label="调用时间范围"
          value={filters.range}
          options={
            filters.range === 'custom'
              ? [{ value: 'custom', label: '自定义时间段', disabled: true }, ...RANGE_OPTIONS]
              : RANGE_OPTIONS
          }
          onChange={(value: Range) => {
            if (value !== 'custom') narrow({ range: value });
          }}
          style={{ width: 140 }}
        />
        <Select
          allowClear
          showSearch
          optionFilterProp="label"
          aria-label="全部 Key"
          placeholder="全部 Key"
          style={{ minWidth: 150 }}
          value={filters.keyId}
          options={keyOptions}
          onChange={(value?: number) => narrow({ keyId: value })}
        />
        <Select
          allowClear
          showSearch
          optionFilterProp="label"
          aria-label="全部模型"
          placeholder="全部模型"
          style={{ minWidth: 150 }}
          value={filters.groupId}
          options={modelOptions}
          onChange={(value?: number) => narrow({ groupId: value })}
        />
        <Select
          allowClear
          showSearch
          optionFilterProp="label"
          aria-label="全部上游"
          placeholder="全部上游"
          style={{ minWidth: 150 }}
          value={filters.upstreamId}
          options={upstreamOptions}
          onChange={(value?: number) => narrow({ upstreamId: value })}
        />
        <Select
          allowClear
          aria-label="全部结果"
          placeholder="全部结果"
          style={{ minWidth: 170 }}
          value={filters.outcome}
          options={OUTCOME_OPTIONS}
          onChange={(value?: CallOutcome) => narrow({ outcome: value })}
        />
        <Select
          allowClear
          aria-label="探测记录：全部"
          placeholder="探测记录：全部"
          style={{ minWidth: 150 }}
          value={filters.probe}
          options={PROBE_OPTIONS}
          onChange={(value?: string) => narrow({ probe: value === 'only' || value === 'exclude' ? value : undefined })}
        />
        <Input
          allowClear
          aria-label="工作台任务"
          placeholder="工作台任务（如 ow-1）"
          style={{ width: 170 }}
          value={filters.workbenchTask ?? ''}
          onChange={(ev) => narrow({ workbenchTask: ev.target.value.trim() || undefined })}
        />
        <Input
          allowClear
          aria-label="工作台轮次"
          placeholder="工作台轮次"
          inputMode="numeric"
          style={{ width: 110 }}
          value={filters.workbenchRound ?? ''}
          onChange={(ev) => narrow({ workbenchRound: ev.target.value.trim() || undefined })}
        />
        <Input
          allowClear
          aria-label="工作台会话"
          placeholder="工作台会话"
          style={{ width: 150 }}
          value={filters.workbenchSession ?? ''}
          onChange={(ev) => narrow({ workbenchSession: ev.target.value.trim() || undefined })}
        />
        <Checkbox
          checked={filters.switched ?? false}
          onChange={(ev) => narrow({ switched: ev.target.checked ? true : undefined })}
        >
          只看切换过的
        </Checkbox>
        {hasFilter && (
          <Button type="link" size="small" onClick={clear}>
            清除筛选
          </Button>
        )}
      </Space>
      {list.error && (
        <Space wrap>
          <Typography.Text type="danger">无法读取调用日志：{list.error}</Typography.Text>
          <Button onClick={list.refresh}>重试</Button>
        </Space>
      )}
      <Table<Call>
        className="call-table"
        rowKey="requestId"
        size="small"
        columns={columns}
        dataSource={rows}
        loading={list.loading}
        scroll={{ x: 1270 }}
        onRow={(row) => ({ onClick: () => setSelected(row.requestId), style: { cursor: 'pointer' } })}
        pagination={{
          current: filters.page,
          pageSize: PAGE_SIZE,
          total: list.data?.total ?? 0,
          showSizeChanger: false,
          showTotal: (total) => `共 ${fmtNumber(total)} 条`,
          onChange: (page) => write(toConditions({ ...filters, page })),
        }}
        locale={{ emptyText: <Empty description="没有符合条件的调用" /> }}
      />
      <Drawer open={selected !== null} width={760} title="调用明细" onClose={() => setSelected(null)} destroyOnHidden>
        {selectedCall && <CallDetail call={selectedCall} />}
        {detail.error && <Typography.Text type="danger">无法读取明细：{detail.error}</Typography.Text>}
      </Drawer>
      <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginTop: 12 }}>
        筛选条件保存在地址栏里，可以把当前视图的地址直接收藏或分享给别的窗口。列表在每次调用后自动刷新。
      </Typography.Paragraph>
    </div>
  );
}
