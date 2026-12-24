// Token组（token group）：把属性相近的上游打包成一组资源，对外是一个模型名（规格 FR-002、FR-041）。

import { App, Button, Drawer, Empty, Form, Input, InputNumber, Modal, Select, Space, Table, Typography } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { api, rangeFromKind } from '../api';
import type { GroupMemberInput, TokenGroup, Upstream } from '../api/types';
import { GroupDetail } from './GroupDetail';
import { useCollection } from '../components/CollectionTools';
import { PageTitle } from '../components/PageTitle';
import { StateTag } from '../components/StateTag';
import { useConfirmDelete } from '../components/ConfirmDelete';
import { useAction } from '../hooks/useAction';
import { useResource } from '../hooks/useResource';
import { fmtNumber, fmtPercent } from '../lib/format';
import { FORM_MODAL_PROPS } from '../lib/formModal';

import { strategyLabels, strategyHints } from '../lib/routing';
import type { RoutingStrategy } from '../api/types';

interface MemberForm {
  upstreamId?: number;
  upstreamModel?: string;
  weight?: number;
}

interface FormValues {
  routingStrategy: RoutingStrategy;
  modelName: string;
  note?: string;
  members: MemberForm[];
}

interface FormModalProps {
  group: TokenGroup | null;
  upstreams: Upstream[];
  onClose: () => void;
  onSaved: () => void;
}

function GroupFormModal({ group, upstreams, onClose, onSaved }: FormModalProps) {
  const { message } = App.useApp();
  const { run, busy } = useAction();
  const [form] = Form.useForm<FormValues>();
  const watchedMembers = Form.useWatch('members', form);
  const editing = group !== null;
  const strategy = Form.useWatch('routingStrategy', form) ?? group?.routingStrategy ?? (editing ? 'legacy' : 'session');

  const initialValues: Partial<FormValues> = group
    ? {
        routingStrategy: group.routingStrategy ?? 'legacy',
        modelName: group.modelName,
        note: group.note,
        members: group.members.map((m) => ({
          upstreamId: m.upstreamId,
          upstreamModel: m.upstreamModel,
          weight: m.weight,
        })),
      }
    : { routingStrategy: 'session', members: [{ weight: 1 }] };

  const currentMembers = watchedMembers ?? initialValues.members ?? [];
  const modelsOf = (upstreamId?: number): string[] => upstreams.find((u) => u.id === upstreamId)?.models ?? [];

  return (
    <Modal
      {...FORM_MODAL_PROPS}
      open
      width={720}
      title={editing ? `编辑 Token组 ${group.modelName}` : '创建 Token组'}
      onCancel={onClose}
      footer={
        <Space>
          <Button onClick={onClose}>取消</Button>
          <Button type="primary" loading={busy} onClick={() => form.submit()}>
            保存
          </Button>
        </Space>
      }
    >
      <Form<FormValues>
        id="group-form"
        form={form}
        layout="vertical"
        initialValues={initialValues}
        scrollToFirstError={{ behavior: 'smooth', block: 'center' }}
        onFinishFailed={({ errorFields }) => {
          const firstError = errorFields.find((f) => f.errors.length > 0)?.errors[0];
          message.warning(firstError ? `无法保存：${firstError}` : '无法保存：请检查标红的配置项');
        }}
        onFinish={async (values) => {
          const input = {
            routingStrategy: values.routingStrategy,
            modelName: values.modelName.trim(),
            note: values.note ?? '',
            members: (values.members ?? []).map<GroupMemberInput>((m) => ({
              upstreamId: m.upstreamId as number,
              upstreamModel: m.upstreamModel as string,
              weight: m.weight ?? 1,
            })),
          };
          const ok = await run(
            () => (editing ? api.patchGroup(group.id, input) : api.createGroup(input)),
            editing ? '已保存' : 'Token组已创建',
          );
          if (ok) {
            onSaved();
            onClose();
          }
        }}
      >
        <Form.Item
          name="modelName"
          label="模型名"
          extra="调用方在请求里填的 model 就是它。例如 coding-standard。字母、数字、点、下划线、连字符、斜杠。"
          rules={[
            { required: true, message: '请填写模型名' },
            {
              pattern: /^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$/,
              message: '只能包含字母、数字、点、下划线、连字符、斜杠，并以字母或数字开头',
            },
          ]}
        >
          <Input maxLength={128} />
        </Form.Item>
        <Form.Item name="routingStrategy" label="调度策略" extra={strategyHints[strategy]}>
          <Select options={Object.entries(strategyLabels).map(([value, label]) => ({ value, label }))} />
        </Form.Item>
        <Form.Item name="note" label="备注">
          <Input.TextArea rows={2} maxLength={500} />
        </Form.Item>
        <Typography.Text strong>成员</Typography.Text>
        <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 8 }}>
          组内成员应属性相近、可以互相替代。某个成员不可用时流量会转给其他成员。同一个上游可以加入多次、各用一个模型；成员的状态按「上游
          + 模型」各自判断，一个模型出问题时只有它下架，同一上游的其他模型照常承接调用。
        </Typography.Text>
        <Form.List
          name="members"
          rules={[
            {
              validator: async (_, value: MemberForm[] | undefined) => {
                if (!value || value.length === 0) throw new Error('至少加入一个成员');
                const seen = new Set<string>();
                for (const m of value) {
                  if (typeof m?.upstreamId !== 'number' || !m?.upstreamModel) continue;
                  const key = `${m.upstreamId}\u0000${m.upstreamModel}`;
                  if (seen.has(key)) throw new Error('同一个上游的同一个模型只能出现一次');
                  seen.add(key);
                }
              },
            },
          ]}
        >
          {(fields, { add, remove }, { errors }) => (
            <>
              {fields.map((field) => {
                const selectedUpstreamId = currentMembers[field.name]?.upstreamId;
                return (
                  <div
                    key={field.key}
                    style={{
                      padding: '10px 12px 0',
                      marginBottom: 10,
                      border: '1px solid #f0f0f0',
                      borderRadius: 6,
                      background: '#fafafa',
                    }}
                  >
                    <Space align="baseline" wrap style={{ width: '100%' }}>
                      <Form.Item
                        name={[field.name, 'upstreamId']}
                        label="上游"
                        rules={[{ required: true, message: '选择上游' }]}
                        style={{ minWidth: 180, marginBottom: 12 }}
                      >
                        <Select
                          placeholder="选择上游"
                          options={upstreams.map((u) => ({ value: u.id, label: u.name }))}
                          onChange={() => form.setFieldValue(['members', field.name, 'upstreamModel'], undefined)}
                        />
                      </Form.Item>
                      <Form.Item
                        name={[field.name, 'upstreamModel']}
                        label="该上游用哪个模型"
                        rules={[{ required: true, message: '选择模型' }]}
                        style={{ minWidth: 180, marginBottom: 12 }}
                      >
                        <Select
                          placeholder="选择模型"
                          options={modelsOf(selectedUpstreamId).map((m) => ({ value: m, label: m }))}
                        />
                      </Form.Item>
                      <Form.Item
                        name={[field.name, 'weight']}
                        label="权重"
                        rules={[{ required: true, message: '填写权重' }]}
                        style={{ marginBottom: 12 }}
                      >
                        <InputNumber min={1} precision={0} style={{ width: 96 }} />
                      </Form.Item>
                      <Button type="link" danger onClick={() => remove(field.name)} disabled={fields.length === 1}>
                        移除
                      </Button>
                    </Space>
                  </div>
                );
              })}
              <Form.ErrorList errors={errors} />
              <Button type="dashed" onClick={() => add({ weight: 1 })} block>
                添加成员
              </Button>
            </>
          )}
        </Form.List>
      </Form>
    </Modal>
  );
}

export default function Groups() {
  const { id } = useParams();
  const navigate = useNavigate();
  const { run } = useAction();
  const { contextHolder, confirmDelete } = useConfirmDelete();
  const groups = useResource(() => api.listGroups());
  const upstreams = useResource(() => api.listUpstreams(), []);
  // 列表里的调用量、成功率与切换次数取自总览的按模型统计（最近 24 小时）。
  const overview = useResource(() => api.overview(rangeFromKind('24h')), []);
  const statsByGroup = new Map((overview.data?.models ?? []).map((m) => [m.groupId, m]));
  const [editing, setEditing] = useState<TokenGroup | null | undefined>(undefined);
  const detail = useResource(() => (id ? api.getGroup(Number(id)) : Promise.resolve(null)), [id]);

  const filtered = useCollection(groups.data ?? [], '搜索组名、成员模型或上游', (g) => [
    g.modelName,
    g.note,
    ...g.members.flatMap((m) => [m.upstreamName, m.upstreamModel]),
  ]);
  const columns: ColumnsType<TokenGroup> = [
    {
      title: 'Token组',
      dataIndex: 'modelName',
      key: 'modelName',
      render: (_, row) => <Link to={`/groups/${row.id}`}>{row.modelName}</Link>,
    },
    {
      title: '成员',
      key: 'members',
      render: (_, row) =>
        row.members.length === 0 ? (
          <Typography.Text type="secondary">没有成员</Typography.Text>
        ) : (
          <Space direction="vertical" size={2}>
            {row.members.map((m, idx) => (
              <Space key={`${m.upstreamId}:${m.upstreamModel}:${idx}`} size={6}>
                <StateTag state={m.effectiveState} reason={m.reason} />
                <span>
                  {m.upstreamName} / {m.upstreamModel}
                  {m.weight !== 1 && <Typography.Text type="secondary"> ×{m.weight}</Typography.Text>}
                </span>
              </Space>
            ))}
          </Space>
        ),
    },
    { title: '调度策略', key: 'strategy', render: (_, g) => strategyLabels[g.routingStrategy ?? 'legacy'] },
    { title: '绑定的 Key', dataIndex: 'keyCount', key: 'keyCount', align: 'right' },
    {
      title: '请求数',
      key: 'requests',
      align: 'right',
      render: (_, row) => fmtNumber(statsByGroup.get(row.id)?.requests ?? 0),
    },
    {
      title: '成功率',
      key: 'rate',
      align: 'right',
      render: (_, row) => {
        const m = statsByGroup.get(row.id);
        return m ? fmtPercent(m.success, m.success + m.failed) : '—';
      },
    },
    {
      title: '切换次数',
      key: 'switched',
      align: 'right',
      render: (_, row) => fmtNumber(statsByGroup.get(row.id)?.switched ?? 0),
    },
    {
      title: '操作',
      key: 'actions',
      render: (_, row) => (
        <Space size={0} wrap>
          <Button type="link" size="small" onClick={() => setEditing(row)}>
            编辑
          </Button>
          <Button
            type="link"
            size="small"
            danger
            onClick={() =>
              confirmDelete({
                title: '删除 Token组',
                what: <b>{row.modelName}</b>,
                impact: () => api.groupDeleteImpact(row.id),
                onConfirm: () => api.deleteGroup(row.id),
                onDone: groups.refresh,
              })
            }
          >
            删除
          </Button>
          <Link to={`/calls?groupId=${row.id}`}>调用日志</Link>
        </Space>
      ),
    },
  ];

  const g = detail.data;

  return (
    <div>
      {contextHolder}
      <PageTitle
        title="Token组"
        hint="Token组：属性相近的上游打包成的一组资源。调用方只看到一个模型名，成员之间的切换对调用方不可见。"
        extra={
          <Button type="primary" onClick={() => setEditing(null)} disabled={(upstreams.data?.length ?? 0) === 0}>
            创建 Token组
          </Button>
        }
      />
      {groups.error && <Typography.Text type="danger">无法读取 Token组：{groups.error}</Typography.Text>}
      {filtered.tools}
      {upstreams.error && <Typography.Text type="danger">无法读取上游：{upstreams.error}</Typography.Text>}
      {upstreams.data?.length === 0 && (
        <p className="setup-hint">
          创建 Token组需要至少一个上游。<Link to="/upstreams">前往新增上游</Link>
        </p>
      )}
      <Table<TokenGroup>
        scroll={{ x: 840 }}
        rowKey="id"
        columns={columns}
        dataSource={filtered.matches}
        loading={groups.loading}
        pagination={false}
        locale={{ emptyText: filtered.empty ?? <Empty description="还没有 Token组" /> }}
      />
      {editing !== undefined && (
        <GroupFormModal
          group={editing}
          upstreams={upstreams.data ?? []}
          onClose={() => setEditing(undefined)}
          onSaved={() => {
            groups.refresh();
            detail.refresh();
          }}
        />
      )}
      <Drawer
        open={id !== undefined}
        width={680}
        title={g ? `Token组 ${g.modelName}` : 'Token组'}
        onClose={() => navigate('/groups')}
        destroyOnHidden
      >
        {g && (
          <GroupDetail
            group={g}
            onEdit={() => setEditing(g)}
            onDelete={async () => {
              const ok = await run(() => api.deleteGroup(g.id));
              if (ok) {
                groups.refresh();
                navigate('/groups');
              }
            }}
          />
        )}
      </Drawer>
    </div>
  );
}
