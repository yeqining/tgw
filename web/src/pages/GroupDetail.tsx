// Token组详情（抽屉里的内容）：调用量、成功率、耗时、切换次数、token 用量的变化，各成员的当前状态与最近事件
//（规格 FR-041、FR-050）。

import { Button, Popconfirm, Space, Statistic, Table, Tag, Typography } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { Link } from 'react-router-dom';
import { api } from '../api';
import type { EventItem, GroupMember, TokenGroup } from '../api/types';
import { StateTag } from '../components/StateTag';
import { TrendChart } from '../components/TrendChart';
import { useResource } from '../hooks/useResource';
import { DAY_MS, fmtDuration, fmtNumber, fmtPercent, fmtTime, fmtTokens } from '../lib/format';
import { EVENT_TYPE_COLOR, EVENT_TYPE_LABEL, reasonLabel } from '../lib/labels';

const MEMBER_COLUMNS: ColumnsType<GroupMember> = [
  {
    title: '成员',
    key: 'member',
    render: (_, row) => (
      <span>
        {row.upstreamName}
        <Typography.Text type="secondary" style={{ marginLeft: 6 }}>
          / {row.upstreamModel}
        </Typography.Text>
      </span>
    ),
  },
  {
    title: '权重',
    dataIndex: 'weight',
    key: 'weight',
    width: 70,
    align: 'right',
  },
  {
    title: '当前状态',
    key: 'state',
    width: 180,
    render: (_, row) => <StateTag state={row.effectiveState} reason={row.reason} />,
  },
];

const EVENT_COLUMNS: ColumnsType<EventItem> = [
  { title: '时间', dataIndex: 'at', key: 'at', width: 170, render: fmtTime },
  {
    title: '成员',
    dataIndex: 'objectName',
    key: 'object',
    render: (value: string) => value || '—',
  },
  {
    title: '事件',
    dataIndex: 'type',
    key: 'type',
    width: 150,
    render: (_, row) => (
      <Tag color={EVENT_TYPE_COLOR[row.type] ?? 'default'}>{EVENT_TYPE_LABEL[row.type] ?? row.type}</Tag>
    ),
  },
  {
    title: '原因',
    dataIndex: 'reason',
    key: 'reason',
    render: (_, row) => (row.reason ? reasonLabel(row.reason) : '—'),
  },
];

interface Props {
  group: TokenGroup;
  onEdit: () => void;
  onDelete: () => Promise<void>;
}

export function GroupDetail({ group, onEdit, onDelete }: Props) {
  const now = Date.now();
  const series = useResource(
    () => api.series({ from: now - DAY_MS, to: now, bucket: 'hour', groupId: group.id }),
    [group.id],
  );
  // 事件按成员各自读取再合并：事件视图只能按单个对象筛选。同一个上游可以有多条成员（规格 FR-002），
  // 事件是上游级别的，所以按上游去重，避免同一个上游的事件被读取并显示多次。
  const upstreamIds = [...new Set(group.members.map((m) => m.upstreamId))];
  const memberKey = upstreamIds.join(',');
  const events = useResource(async () => {
    const pages = await Promise.all(
      upstreamIds.map((id) => api.listEvents({ objectType: 'upstream', objectId: id, page: 1, pageSize: 8 })),
    );
    return pages
      .flatMap((p) => p.items)
      .sort((a, b) => b.at - a.at)
      .slice(0, 8);
  }, [memberKey]);

  const stats = group.stats;
  const duration = (ms: number | undefined) => (ms === undefined ? '—' : fmtDuration(ms));

  return (
    <>
      <Space style={{ marginBottom: 12 }} wrap>
        <Button type="primary" onClick={onEdit}>
          编辑
        </Button>
        <Popconfirm
          title="删除这个 Token组"
          description="删除后不再恢复，使用它的对外 Key 会失去对这个 Token组的访问。"
          okText="删除"
          okButtonProps={{ danger: true }}
          onConfirm={onDelete}
        >
          <Button danger>删除</Button>
        </Popconfirm>
        <Link to={`/calls?groupId=${group.id}`}>查看调用日志</Link>
      </Space>
      {group.note && <Typography.Paragraph type="secondary">{group.note}</Typography.Paragraph>}
      <div className="group-stats">
        <Statistic title="请求数" value={stats?.requests ?? 0} />
        <Statistic title="成功率" value={stats ? fmtPercent(stats.success, stats.success + stats.failed) : '—'} />
        <Statistic title="切换次数" value={stats?.switched ?? 0} />
        <Statistic title="平均耗时" value={duration(stats?.avgDurationMs)} />
        <Statistic title="P95 耗时" value={duration(stats?.p95DurationMs)} />
        <Statistic
          title="token 用量"
          value={stats ? `${fmtTokens(stats.inputTokens)} / ${fmtTokens(stats.outputTokens)}` : '—'}
        />
      </div>
      {series.error ? (
        <Typography.Text type="danger">无法读取调用趋势：{series.error}</Typography.Text>
      ) : (
        <TrendChart data={series.data} />
      )}
      <Typography.Title level={5}>成员</Typography.Title>
      <Table<GroupMember>
        scroll={{ x: 520 }}
        rowKey={(row) => `${row.upstreamId}\u0000${row.upstreamModel}`}
        size="small"
        pagination={false}
        columns={MEMBER_COLUMNS}
        dataSource={group.members}
      />
      <Typography.Title level={5}>最近事件</Typography.Title>
      <Table<EventItem>
        scroll={{ x: 520 }}
        rowKey="id"
        size="small"
        pagination={false}
        columns={EVENT_COLUMNS}
        dataSource={events.data ?? []}
        loading={events.loading}
        locale={{ emptyText: '最近没有事件' }}
      />
      {events.error && <Typography.Text type="danger">无法读取事件：{events.error}</Typography.Text>}
      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
        统计为最近 24 小时；绑定了 {fmtNumber(group.keyCount)} 个对外 Key。
      </Typography.Text>
    </>
  );
}
