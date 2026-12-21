// 事件视图：上下架、阈值触发与配置变更的流水，可按对象与时间筛选（规格 FR-046、FR-050）。

import { Button, Empty, Select, Space, Table, Tag, Typography } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { api, RANGE_KINDS, RANGE_LABELS, rangeFromKind } from '../api';
import type { RangeKind } from '../api';
import type { EventItem, EventType } from '../api/types';
import { PageTitle } from '../components/PageTitle';
import { useResource } from '../hooks/useResource';
import { useUrlState } from '../hooks/useUrlState';
import { fmtNumber, fmtTime } from '../lib/format';
import {
  EVENT_TYPE_COLOR,
  EVENT_TYPE_LABEL,
  EVENT_TYPE_OPTIONS,
  OBJECT_TYPE_LABEL,
  SOURCE_LABEL,
  reasonLabel,
} from '../lib/labels';

type Range = RangeKind | 'all';

const RANGE_OPTIONS = [
  { value: 'all', label: '全部时间' },
  ...RANGE_KINDS.map((k) => ({ value: k, label: RANGE_LABELS[k] })),
];

/** 可以按对象筛选的事件对象类型；与后端写入 events.object_type 的取值一致。 */
const OBJECT_TYPES = Object.keys(OBJECT_TYPE_LABEL);

const PAGE_SIZE = 30;

interface Filters {
  range: Range;
  type?: EventType;
  objectType?: string;
  objectId?: number;
  page: number;
}

function readFilters(params: URLSearchParams): Filters {
  const id = (key: string) => {
    const n = Number(params.get(key));
    return Number.isInteger(n) && n > 0 ? n : undefined;
  };
  const range = params.get('range');
  const type = params.get('type') ?? '';
  const objectType = params.get('objectType') ?? '';
  return {
    range: range === '1h' || range === '24h' || range === '7d' || range === 'all' ? range : '24h',
    type: type in EVENT_TYPE_LABEL ? (type as EventType) : undefined,
    objectType: OBJECT_TYPES.includes(objectType) ? objectType : undefined,
    objectId: id('objectId'),
    page: id('page') ?? 1,
  };
}

function toConditions(f: Filters): Record<string, string | undefined> {
  return {
    range: f.range === '24h' ? undefined : f.range,
    type: f.type,
    objectType: f.objectType,
    objectId: f.objectId === undefined ? undefined : String(f.objectId),
    page: f.page > 1 ? String(f.page) : undefined,
  };
}

/** 把事件的 detail（JSON 文本）排成便于阅读的样子。 */
function prettyDetail(detail: string): string {
  if (!detail) return '';
  try {
    return JSON.stringify(JSON.parse(detail), null, 2);
  } catch {
    return detail;
  }
}

/** 事件针对单个模型时（2026-12-21 起健康判定按模型进行）detail 里有 model；对象一栏把它接在上游名称后面。 */
function detailModel(detail: string): string {
  if (!detail) return '';
  try {
    const model = JSON.parse(detail)?.model;
    return typeof model === 'string' ? model : '';
  } catch {
    return '';
  }
}

const COLUMNS: ColumnsType<EventItem> = [
  { title: '时间', dataIndex: 'at', key: 'at', width: 180, render: fmtTime },
  {
    title: '事件',
    dataIndex: 'type',
    key: 'type',
    width: 170,
    render: (_, row) => (
      <Tag color={EVENT_TYPE_COLOR[row.type] ?? 'default'}>{EVENT_TYPE_LABEL[row.type] ?? row.type}</Tag>
    ),
  },
  {
    title: '对象',
    key: 'object',
    render: (_, row) => (
      <span>
        <Typography.Text type="secondary" style={{ marginRight: 6 }}>
          {OBJECT_TYPE_LABEL[row.objectType] ?? row.objectType}
        </Typography.Text>
        {row.objectName || (row.objectId > 0 ? `#${row.objectId}` : '')}
        {detailModel(row.detail) && (
          <Typography.Text type="secondary" style={{ marginLeft: 6 }}>
            · {detailModel(row.detail)}
          </Typography.Text>
        )}
      </span>
    ),
  },
  {
    title: '原因',
    dataIndex: 'reason',
    key: 'reason',
    render: (_, row) => (row.reason ? reasonLabel(row.reason) : '—'),
  },
  {
    title: '来源',
    dataIndex: 'source',
    key: 'source',
    width: 80,
    render: (_, row) => (
      <Tag color={row.source === 'user' ? 'purple' : undefined}>{SOURCE_LABEL[row.source] ?? row.source}</Tag>
    ),
  },
  {
    title: '详情',
    dataIndex: 'detail',
    key: 'detail',
    render: (_, row) =>
      row.detail ? (
        <pre className="mono" style={{ margin: 0, fontSize: 12, whiteSpace: 'pre-wrap', wordBreak: 'break-all' }}>
          {prettyDetail(row.detail)}
        </pre>
      ) : (
        <Typography.Text type="secondary">—</Typography.Text>
      ),
  },
];

export default function Events() {
  const { params, write, clear } = useUrlState();
  const queryKey = params.toString();
  const filters = readFilters(params);
  // 读取依赖地址栏里的条件：条件变化时重新拉取。
  const list = useResource(
    () =>
      api.listEvents({
        from: filters.range === 'all' ? undefined : rangeFromKind(filters.range).from,
        type: filters.type,
        objectType: filters.objectType,
        objectId: filters.objectId,
        page: filters.page,
        pageSize: PAGE_SIZE,
      }),
    [queryKey],
  );
  // 选了对象类型之后才去读对应的对象列表，用来把 id 显示成名称并提供下拉选择。
  const objectType = filters.objectType;
  const objects = useResource(async (): Promise<{ id: number; name: string }[]> => {
    switch (objectType) {
      case 'upstream':
        return (await api.listUpstreams()).map((u) => ({ id: u.id, name: u.name }));
      case 'group':
        return (await api.listGroups()).map((g) => ({ id: g.id, name: g.modelName }));
      case 'key':
      case 'issued_key':
        return (await api.listKeys()).map((k) => ({ id: k.id, name: k.name }));
      case 'threshold':
        return (await api.listThresholds()).map((t) => ({ id: t.id, name: t.name }));
      default:
        return [];
    }
  }, [objectType]);

  const hasFilter =
    filters.range !== '24h' ||
    filters.type !== undefined ||
    filters.objectType !== undefined ||
    filters.objectId !== undefined;
  const pickObject = objectType !== undefined && objectType !== 'settings';
  const objectOptions = (objects.data ?? []).map((o) => ({ value: o.id, label: o.name }));

  return (
    <div>
      <PageTitle
        title="事件"
        hint="上游的上下架、阈值的触发与恢复、人工干预和配置变更，按时间倒序。每个状态变化都能在这里找到原因。"
        extra={
          <Typography.Text type="secondary">
            共 {fmtNumber(list.data?.total)} 条{hasFilter ? '（已筛选）' : ''}
          </Typography.Text>
        }
      />
      <Space className="filters-bar" wrap>
        <Select
          aria-label="事件时间范围"
          value={filters.range}
          options={RANGE_OPTIONS}
          onChange={(value: Range) => write(toConditions({ ...filters, range: value, page: 1 }))}
          style={{ width: 140 }}
        />
        <Select
          allowClear
          aria-label="全部事件类型"
          placeholder="全部事件类型"
          style={{ minWidth: 170 }}
          value={filters.type}
          options={EVENT_TYPE_OPTIONS}
          onChange={(value?: EventType) => write(toConditions({ ...filters, type: value, page: 1 }))}
        />
        <Select
          allowClear
          aria-label="全部对象类型"
          placeholder="全部对象类型"
          style={{ minWidth: 150 }}
          value={filters.objectType}
          options={OBJECT_TYPES.map((value) => ({ value, label: OBJECT_TYPE_LABEL[value] }))}
          onChange={(value?: string) =>
            write(toConditions({ ...filters, objectType: value, objectId: undefined, page: 1 }))
          }
        />
        <Select
          allowClear
          showSearch
          optionFilterProp="label"
          aria-label="事件对象"
          disabled={!pickObject}
          loading={objects.loading}
          placeholder={pickObject ? `全部${OBJECT_TYPE_LABEL[objectType]}` : '先选择对象类型'}
          style={{ minWidth: 190 }}
          value={filters.objectId}
          options={objectOptions}
          onChange={(value?: number) => write(toConditions({ ...filters, objectId: value, page: 1 }))}
        />
        {hasFilter && (
          <Button type="link" size="small" onClick={clear}>
            清除筛选
          </Button>
        )}
      </Space>
      {list.error && (
        <Space wrap>
          <Typography.Text type="danger">无法读取事件：{list.error}</Typography.Text>
          <Button onClick={list.refresh}>重试</Button>
        </Space>
      )}
      <Table<EventItem>
        scroll={{ x: 880 }}
        rowKey="id"
        size="small"
        columns={COLUMNS}
        dataSource={list.data?.items ?? []}
        loading={list.loading}
        pagination={{
          current: filters.page,
          pageSize: PAGE_SIZE,
          total: list.data?.total ?? 0,
          showSizeChanger: false,
          showTotal: (total) => `共 ${fmtNumber(total)} 条`,
          onChange: (page) => write(toConditions({ ...filters, page })),
        }}
        locale={{ emptyText: <Empty description="这段时间没有事件" /> }}
      />
      <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginTop: 12 }}>
        「阈值本应拒绝」只出现在「仅观察」模式的阈值上：调用照常放行，但记下这次调用在拦截模式下会被拒绝。
        事件的保留期与调用记录相同，在「系统设置」里调整。
      </Typography.Paragraph>
    </div>
  );
}
