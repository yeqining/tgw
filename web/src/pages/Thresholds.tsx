// 阈值：挂在「上游」或「对外 Key」上的窗口用量上限（规格 FR-026～FR-037、FR-044、FR-061）。
//
// 计量单位有调用次数与流量（token）两种；从上游页或对外 Key 页点「添加阈值」进来时，地址里带着
// ownerType / ownerId / new=1：列表按这个对象筛选，并直接打开预填好对象的新增表单。

import {
  Button,
  Divider,
  Empty,
  Form,
  Input,
  InputNumber,
  Modal,
  Popconfirm,
  Radio,
  Select,
  Space,
  Table,
  Tag,
  Typography,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useState } from 'react';
import { api } from '../api';
import type {
  IssuedKey,
  OwnerType,
  Threshold,
  ThresholdInput,
  ThresholdMode,
  ThresholdUnit,
  Upstream,
  WindowKind,
} from '../api/types';
import { useCollection } from '../components/CollectionTools';
import { PageTitle } from '../components/PageTitle';
import { ThresholdBar } from '../components/ThresholdBar';
import { TokenCount } from '../components/TokenCount';
import { TimeZoneSelect } from '../components/TimeZoneSelect';
import { useAction } from '../hooks/useAction';
import { useResource } from '../hooks/useResource';
import { useUrlState } from '../hooks/useUrlState';
import {
  DAY_MS,
  fmtNumber,
  fmtTime,
  fmtWindow,
  HOUR_MS,
  MINUTE_MS,
  splitTokens,
  tokensFromScale,
  TOKEN_SCALES,
} from '../lib/format';
import type { TokenScale } from '../lib/format';
import { FORM_MODAL_PROPS } from '../lib/formModal';
import { OWNER_LABEL, WINDOW_KIND_HINT, WINDOW_KIND_LABEL } from '../lib/labels';

/** 计量单位（FR-026）：requests 按次数，tokens 按流量。 */
const UNIT_LABELS: Record<ThresholdUnit, string> = { requests: '次数', tokens: '流量（token）' };

type Unit = 'minute' | 'hour' | 'day';

const UNIT_MS: Record<Unit, number> = { minute: MINUTE_MS, hour: HOUR_MS, day: DAY_MS };

const UNIT_OPTIONS: { value: Unit; label: string }[] = [
  { value: 'minute', label: '分钟' },
  { value: 'hour', label: '小时' },
  { value: 'day', label: '天' },
];

/** 常用的窗口长度，点一下直接填入。 */
const QUICK_PICKS: { label: string; windowSize: number; windowUnit: Unit }[] = [
  { label: '1 小时', windowSize: 1, windowUnit: 'hour' },
  { label: '5 小时', windowSize: 5, windowUnit: 'hour' },
  { label: '每天', windowSize: 1, windowUnit: 'day' },
];

/** 滑动窗口的已用量随时间变化，没有事件时也要定时重新读取。 */
const REFRESH_MS = 30_000;

interface FormValues {
  ownerType: OwnerType;
  ownerId: number;
  name: string;
  unit: ThresholdUnit;
  windowKind: WindowKind;
  windowSize: number;
  windowUnit: Unit;
  timezone?: string;
  /** 上限的数值部分：次数语义下就是次数，流量语义下要乘 limitScale。 */
  limitAmount: number;
  /** 流量语义下的数量级；次数语义下不使用（FR-063）。 */
  limitScale: TokenScale;
  mode: ThresholdMode;
}

interface OwnerRef {
  type: OwnerType;
  id: number;
}

interface OwnerOption {
  type: OwnerType;
  id: number;
  label: string;
}

const ownerKey = (owner: OwnerRef) => `${owner.type}:${owner.id}`;

function unitOf(ms: number): Unit {
  if (ms % DAY_MS === 0) return 'day';
  if (ms % HOUR_MS === 0) return 'hour';
  return 'minute';
}

function splitSize(ms: number): { windowSize: number; windowUnit: Unit } {
  const windowUnit = unitOf(ms);
  return { windowSize: ms / UNIT_MS[windowUnit], windowUnit };
}

function toInput(v: FormValues): ThresholdInput {
  return {
    ownerType: v.ownerType,
    ownerId: v.ownerId,
    name: v.name.trim(),
    unit: v.unit,
    windowKind: v.windowKind,
    windowSizeMs: v.windowSize * UNIT_MS[v.windowUnit],
    // 只有日历对齐用到时区；其他语义下清空。
    timezone: v.windowKind === 'calendar' ? (v.timezone ?? '').trim() : '',
    limitCount: v.unit === 'tokens' ? (tokensFromScale(v.limitAmount, v.limitScale) ?? 0) : v.limitAmount,
    mode: v.mode,
  };
}

function readOwnerRef(params: URLSearchParams): OwnerRef | null {
  const type = params.get('ownerType');
  const id = Number(params.get('ownerId'));
  if ((type !== 'upstream' && type !== 'issued_key') || !Number.isInteger(id) || id <= 0) return null;
  return { type, id };
}

interface FormModalProps {
  threshold: Threshold | null;
  owners: OwnerOption[];
  defaultTimezone: string;
  initialOwner?: OwnerRef;
  onClose: () => void;
  onSaved: () => void;
}

function ThresholdFormModal({ threshold, owners, defaultTimezone, initialOwner, onClose, onSaved }: FormModalProps) {
  const { run, busy } = useAction();
  const [form] = Form.useForm<FormValues>();
  const editing = threshold !== null;
  // 修改时按 token 个数回填「数值 + 数量级」；次数语义下这两个值不使用，原样带上。
  const limitParts = splitTokens(threshold?.limitCount ?? 100);

  const initialValues: FormValues = threshold
    ? {
        ownerType: threshold.ownerType,
        ownerId: threshold.ownerId,
        name: threshold.name,
        unit: threshold.unit,
        windowKind: threshold.windowKind,
        ...splitSize(threshold.windowSizeMs),
        timezone: threshold.timezone || defaultTimezone,
        limitAmount: limitParts.amount,
        limitScale: limitParts.scale,
        mode: threshold.mode,
      }
    : {
        ownerType: initialOwner?.type ?? 'upstream',
        ownerId: initialOwner?.id as number,
        name: '',
        unit: 'requests',
        windowKind: 'fixed',
        windowSize: 5,
        windowUnit: 'hour',
        timezone: defaultTimezone,
        limitAmount: limitParts.amount,
        limitScale: limitParts.scale,
        mode: 'enforce',
      };
  const ownerType = Form.useWatch('ownerType', form) ?? initialValues.ownerType;
  const windowKind = Form.useWatch('windowKind', form) ?? initialValues.windowKind;
  const windowUnit = Form.useWatch('windowUnit', form) ?? initialValues.windowUnit;
  const unit = Form.useWatch('unit', form) ?? initialValues.unit;
  const limitAmount = Form.useWatch('limitAmount', form);
  const limitScale = Form.useWatch('limitScale', form) ?? initialValues.limitScale;

  // 输入框旁显示的换算结果：次数语义下就是数值本身，流量语义下是「数值 × 数量级」。
  const limitTotal =
    unit === 'tokens'
      ? tokensFromScale(limitAmount ?? 0, limitScale)
      : limitAmount && limitAmount > 0
        ? limitAmount
        : null;

  const quickPicks = QUICK_PICKS.filter(
    (pick) => windowKind !== 'calendar' || DAY_MS % (pick.windowSize * UNIT_MS[pick.windowUnit]) === 0,
  );

  return (
    <Modal
      {...FORM_MODAL_PROPS}
      open
      width={640}
      title={editing ? `编辑阈值 ${threshold.name}` : '新增阈值'}
      onCancel={onClose}
      footer={
        <Space>
          <Button onClick={onClose}>取消</Button>
          <Button type="primary" htmlType="submit" form="threshold-form" loading={busy}>
            保存
          </Button>
        </Space>
      }
    >
      <Form<FormValues>
        id="threshold-form"
        form={form}
        layout="vertical"
        initialValues={initialValues}
        onFinish={async (values) => {
          const input = toInput(values);
          const ok = await run(
            () => (editing ? api.patchThreshold(threshold.id, input) : api.createThreshold(input)),
            editing ? '已保存，立即生效' : '阈值已创建',
          );
          if (ok) {
            onSaved();
            onClose();
          }
        }}
      >
        <Form.Item name="ownerType" label="作用在谁身上" rules={[{ required: true }]}>
          <Radio.Group
            options={(Object.keys(OWNER_LABEL) as OwnerType[]).map((value) => ({ value, label: OWNER_LABEL[value] }))}
            onChange={() => form.setFieldValue('ownerId', undefined)}
          />
        </Form.Item>
        <Form.Item name="ownerId" label={OWNER_LABEL[ownerType]} rules={[{ required: true, message: '请选择对象' }]}>
          <Select
            showSearch
            optionFilterProp="label"
            placeholder={`选择${OWNER_LABEL[ownerType]}`}
            options={owners.filter((o) => o.type === ownerType).map((o) => ({ value: o.id, label: o.label }))}
          />
        </Form.Item>
        <Form.Item
          name="name"
          label="名称"
          extra="达到上限时，拒绝调用的提示里会带上这个名称"
          rules={[{ required: true, whitespace: true, message: '请填写名称' }]}
        >
          <Input maxLength={64} placeholder={unit === 'tokens' ? '例如 每天 500M token' : '例如 每 5 小时 300 次'} />
        </Form.Item>
        <Form.Item
          label="窗口长度"
          required
          extra={
            windowKind === 'calendar' ? '日历对齐的窗口长度必须能整除 24 小时，且不超过一天。' : '必须是整分钟数。'
          }
        >
          <Space.Compact style={{ width: '100%' }}>
            <Form.Item
              name="windowSize"
              noStyle
              rules={[
                { required: true, message: '请填写窗口长度' },
                {
                  validator: async (_rule, value: number | null | undefined) => {
                    if (value === undefined || value === null) return;
                    const ms = value * UNIT_MS[windowUnit];
                    if (ms <= 0) throw new Error('窗口长度必须大于 0');
                    if (windowKind === 'calendar' && (ms > DAY_MS || DAY_MS % ms !== 0)) {
                      throw new Error('日历对齐的窗口长度必须能整除 24 小时，且不超过一天');
                    }
                  },
                },
              ]}
            >
              <InputNumber min={1} precision={0} style={{ width: '60%' }} />
            </Form.Item>
            <Form.Item name="windowUnit" noStyle>
              <Select options={UNIT_OPTIONS} style={{ width: '40%' }} />
            </Form.Item>
          </Space.Compact>
        </Form.Item>
        <Space size="small" style={{ marginBottom: 16 }}>
          <Typography.Text type="secondary">常用：</Typography.Text>
          {quickPicks.map((pick) => (
            <Button
              key={pick.label}
              size="small"
              onClick={() => form.setFieldsValue({ windowSize: pick.windowSize, windowUnit: pick.windowUnit })}
            >
              {pick.label}
            </Button>
          ))}
        </Space>
        <Form.Item name="windowKind" label="窗口语义" extra={WINDOW_KIND_HINT[windowKind]} rules={[{ required: true }]}>
          <Radio.Group
            options={(Object.keys(WINDOW_KIND_LABEL) as WindowKind[]).map((value) => ({
              value,
              label: WINDOW_KIND_LABEL[value],
            }))}
          />
        </Form.Item>
        {windowKind === 'calendar' && (
          <Form.Item
            name="timezone"
            label="时区"
            extra="窗口按这个时区的自然时间边界对齐"
            rules={[{ required: true, whitespace: true, message: '请选择时区' }]}
          >
            <TimeZoneSelect placeholder="例如 Asia/Shanghai" />
          </Form.Item>
        )}
        <Form.Item
          name="unit"
          label="计量单位"
          extra={
            unit === 'tokens'
              ? '按窗口内消耗的 token 总量（输入与输出之和）限制，适合按流量计费的 plan。用量在响应完成后才记账，单次调用可能略超上限。'
              : '按调用次数限制：一次调用只计一次，网关内部的切换不重复计数。'
          }
          rules={[{ required: true }]}
        >
          <Radio.Group
            options={(Object.keys(UNIT_LABELS) as ThresholdUnit[]).map((value) => ({
              value,
              label: UNIT_LABELS[value],
            }))}
          />
        </Form.Item>
        <Form.Item
          label={unit === 'tokens' ? '上限（token）' : '上限（调用次数）'}
          required
          extra={
            unit === 'tokens'
              ? '窗口内最多消耗多少 token。已用量在响应完成后记账；降低上限到已用量之下是允许的，保存后立即视为达到上限。'
              : '一次调用只计一次，网关内部的切换不重复计数。降低上限到已用量之下是允许的，保存后立即视为达到上限。'
          }
        >
          <Space.Compact style={{ width: '100%' }}>
            {/* 外层没有 name，antd 不会替它生成 htmlFor；标签要靠 aria-label 关联到数字框上。 */}
            <Form.Item
              name="limitAmount"
              noStyle
              rules={[
                { required: true, message: '请填写上限' },
                {
                  validator: async (_rule, value: number | null | undefined) => {
                    if (value === undefined || value === null) return;
                    if (unit === 'tokens' && tokensFromScale(value, limitScale) === null) {
                      throw new Error('上限超出可表示的范围');
                    }
                  },
                },
              ]}
            >
              <InputNumber
                min={1}
                precision={0}
                aria-label={unit === 'tokens' ? '上限（token）' : '上限（调用次数）'}
                style={{ width: unit === 'tokens' ? '50%' : 160 }}
              />
            </Form.Item>
            {unit === 'tokens' ? (
              <Form.Item name="limitScale" noStyle>
                <Select
                  aria-label="上限的单位"
                  // 只有四个数量级，不需要虚拟滚动；关掉后下拉里每个选项都在 DOM 中。
                  virtual={false}
                  options={TOKEN_SCALES.map((s) => ({ value: s.value, label: s.label }))}
                  style={{ width: '50%' }}
                />
              </Form.Item>
            ) : (
              // 次数语义下单位固定，只做展示；隐藏的 limitScale 保留上次选的数量级，切回流量时不丢。
              <Input readOnly value="次" style={{ width: 48, textAlign: 'center' }} />
            )}
          </Space.Compact>
          {limitTotal !== null && (
            <div>
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                即 {fmtNumber(limitTotal)} {unit === 'tokens' ? '个 token' : '次'}
              </Typography.Text>
            </div>
          )}
        </Form.Item>
        <Form.Item name="mode" label="模式" rules={[{ required: true }]}>
          <Radio.Group
            options={[
              { value: 'enforce', label: '拦截：挂在对外 Key 上则拒绝调用，挂在上游上下架到窗口重置' },
              { value: 'observe', label: '仅观察：照常放行，只记录本应拒绝的调用' },
            ]}
          />
        </Form.Item>
      </Form>
    </Modal>
  );
}

interface Draft {
  threshold: Threshold | null;
  owner?: OwnerRef;
}

export default function Thresholds() {
  const { run } = useAction();
  const { params, write } = useUrlState();
  const thresholds = useResource(() => api.listThresholds(), [], undefined, REFRESH_MS);
  const upstreams = useResource(() => api.listUpstreams(), []);
  const keys = useResource(() => api.listKeys(), []);
  const settings = useResource(() => api.getSettings(), []);
  const filter = readOwnerRef(params);
  const [draft, setDraft] = useState<Draft | undefined>(() =>
    params.get('new') === '1' ? { threshold: null, owner: filter ?? undefined } : undefined,
  );

  const owners: OwnerOption[] = [
    ...(upstreams.data ?? []).map((u: Upstream) => ({ type: 'upstream' as const, id: u.id, label: u.name })),
    ...(keys.data ?? []).map((k: IssuedKey) => ({
      type: 'issued_key' as const,
      id: k.id,
      label: `${k.name}（${k.keyHint}）`,
    })),
  ];
  const ownerName = (t: Threshold) =>
    owners.find((o) => o.type === t.ownerType && o.id === t.ownerId)?.label ?? t.ownerName;

  // 改筛选、关掉表单时都去掉 new=1，否则下次进入这个地址又会直接打开表单。
  const filterConditions = filter ? { ownerType: filter.type, ownerId: String(filter.id) } : {};
  const setFilter = (value: string | undefined) => {
    if (!value) {
      write({});
      return;
    }
    const [type, id] = value.split(':');
    write({ ownerType: type, ownerId: id });
  };

  const closeDraft = () => {
    setDraft(undefined);
    write(filterConditions);
  };

  const columns: ColumnsType<Threshold> = [
    {
      title: '作用对象',
      key: 'owner',
      render: (_, row) => (
        <span>
          <Tag>{OWNER_LABEL[row.ownerType]}</Tag>
          {ownerName(row)}
        </span>
      ),
    },
    { title: '名称', dataIndex: 'name', key: 'name', width: 190 },
    {
      title: '窗口',
      key: 'window',
      width: 210,
      render: (_, row) => (
        <span>
          {WINDOW_KIND_LABEL[row.windowKind]} · {fmtWindow(row.windowSizeMs)}
          {row.timezone && (
            <Typography.Text type="secondary" style={{ marginLeft: 6, fontSize: 12 }}>
              {row.timezone}
            </Typography.Text>
          )}
        </span>
      ),
    },
    {
      title: '模式',
      dataIndex: 'mode',
      key: 'mode',
      width: 90,
      render: (_, row) => (row.mode === 'observe' ? <Tag color="blue">仅观察</Tag> : <Tag>拦截</Tag>),
    },
    {
      title: '上限',
      dataIndex: 'limitCount',
      key: 'limitCount',
      width: 110,
      align: 'right',
      render: (_, row) => (
        <span style={{ whiteSpace: 'nowrap' }}>
          {row.unit === 'tokens' ? (
            <>
              <TokenCount value={row.limitCount} /> Token
            </>
          ) : (
            `${fmtNumber(row.limitCount)} 次`
          )}
        </span>
      ),
    },
    { title: '已用', key: 'used', width: 220, render: (_, row) => <ThresholdBar threshold={row} /> },
    {
      title: '下次重置',
      key: 'reset',
      width: 170,
      render: (_, row) =>
        row.usage.resetAt === null ? (
          <Typography.Text type="secondary">尚未开始</Typography.Text>
        ) : (
          fmtTime(row.usage.resetAt)
        ),
    },
    {
      title: '最近触发',
      key: 'triggered',
      width: 170,
      render: (_, row) =>
        row.usage.lastTriggeredAt === null ? (
          <Typography.Text type="secondary">—</Typography.Text>
        ) : (
          fmtTime(row.usage.lastTriggeredAt)
        ),
    },
    {
      title: '操作',
      key: 'actions',
      width: 110,
      render: (_, row) => (
        <Space size={0}>
          <Button type="link" size="small" onClick={() => setDraft({ threshold: row })}>
            编辑
          </Button>
          <Popconfirm
            title="删除这条阈值"
            description="删除后它不再限制调用，已用量记录一并删除。"
            okText="删除"
            okButtonProps={{ danger: true }}
            onConfirm={() => run(() => api.deleteThreshold(row.id), '已删除')}
          >
            <Button type="link" size="small" danger>
              删除
            </Button>
          </Popconfirm>
        </Space>
      ),
    },
  ];

  const rows = (thresholds.data ?? []).filter(
    (t) => filter === null || (t.ownerType === filter.type && t.ownerId === filter.id),
  );
  const filtered = useCollection(rows, '搜索阈值名称、对象或模式', (t) => [
    t.name,
    t.ownerName,
    t.mode === 'observe' ? '仅观察' : '拦截',
  ]);
  const filterLabel = filter
    ? `${OWNER_LABEL[filter.type]} · ${owners.find((o) => o.type === filter.type && o.id === filter.id)?.label ?? filter.id}`
    : '';

  return (
    <div>
      <PageTitle
        title="阈值"
        hint="「某个时间窗口内最多用多少」。计量单位可以是调用次数或流量（token 总量）；挂在对外 Key 上：达到上限后拒绝调用；挂在上游上：达到上限后下架，窗口重置后自动上架。"
        extra={
          <Button
            type="primary"
            onClick={() => setDraft({ threshold: null, owner: filter ?? undefined })}
            disabled={owners.length === 0}
          >
            新增阈值
          </Button>
        }
      />
      <Space className="filters-bar" wrap>
        <Typography.Text type="secondary">只看某个对象：</Typography.Text>
        <Select
          allowClear
          showSearch
          optionFilterProp="label"
          placeholder="全部"
          style={{ width: 'min(280px, 68vw)' }}
          value={filter ? ownerKey(filter) : undefined}
          onChange={(value?: string) => setFilter(value)}
          options={owners.map((o) => ({ value: ownerKey(o), label: `${OWNER_LABEL[o.type]} · ${o.label}` }))}
        />
        {filter && (
          <Typography.Text type="secondary">
            只显示挂在 {filterLabel} 上的阈值；要换一个对象，先清除筛选。
          </Typography.Text>
        )}
      </Space>
      {thresholds.error && <Typography.Text type="danger">无法读取阈值：{thresholds.error}</Typography.Text>}
      {filtered.tools}
      <Table<Threshold>
        rowKey="id"
        columns={columns}
        dataSource={filtered.matches}
        loading={thresholds.loading}
        pagination={false}
        scroll={{ x: 1240 }}
        locale={{ emptyText: filtered.empty ?? <Empty description={filter ? '这个对象上还没有阈值' : '还没有阈值'} /> }}
      />
      <details className="threshold-help">
        <summary>如何选择时间窗口和计量单位</summary>
        <Divider orientation="left" plain>
          三种窗口语义
        </Divider>
        <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginBottom: 4 }}>
          {WINDOW_KIND_LABEL.fixed}：{WINDOW_KIND_HINT.fixed}
        </Typography.Paragraph>
        <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginBottom: 4 }}>
          {WINDOW_KIND_LABEL.sliding}：{WINDOW_KIND_HINT.sliding}
        </Typography.Paragraph>
        <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginBottom: 4 }}>
          {WINDOW_KIND_LABEL.calendar}：{WINDOW_KIND_HINT.calendar}
        </Typography.Paragraph>
        <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginBottom: 4 }}>
          计量单位「次数」：一次调用只计一次，网关内部的切换不重复计数；因组内没有可用成员而失败的调用，不占用对外 Key
          的额度。
        </Typography.Paragraph>
        <Typography.Paragraph type="secondary" style={{ fontSize: 12 }}>
          计量单位「流量（token）」：按窗口内上游报告的 token 用量（输入与输出之和）记账，适合按流量计费的
          plan。用量要到响应完成后才确定，所以调用前只检查已用量是否达到上限，最后一次放行的调用可能略超上限；上游没有报告用量的调用不计入。
        </Typography.Paragraph>
      </details>
      {draft !== undefined && (
        <ThresholdFormModal
          threshold={draft.threshold}
          initialOwner={draft.owner}
          owners={owners}
          defaultTimezone={settings.data?.timezone || 'Asia/Shanghai'}
          onClose={closeDraft}
          onSaved={thresholds.refresh}
        />
      )}
    </div>
  );
}
