// 对外 Key：网关签发给 agent 的凭据。明文只在创建时显示一次（规格 FR-043、FR-055，User Story 4 场景 9）。

import { Alert, Button, DatePicker, Form, Input, Modal, Popconfirm, Select, Space, Table, Tag, Typography } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import dayjs, { type Dayjs } from 'dayjs';
import { useState } from 'react';
import { Link } from 'react-router-dom';
import { api } from '../api';
import type { CreatedKey, IssuedKey, TokenGroup } from '../api/types';
import { KeyConnectInfo, CopyButton } from '../components/KeyConnectInfo';
import { useCollection } from '../components/CollectionTools';
import { PageTitle } from '../components/PageTitle';
import { ThresholdBar } from '../components/ThresholdBar';
import { useAction } from '../hooks/useAction';
import { useResource } from '../hooks/useResource';
import { fmtTime } from '../lib/format';
import { FORM_MODAL_PROPS } from '../lib/formModal';
import { KEY_STATUS_LABEL } from '../lib/labels';

const STATUS_COLOR: Record<string, string> = { active: 'green', disabled: 'orange', revoked: 'red' };

interface FormValues {
  name: string;
  expiresAt?: Dayjs | null;
  groupIds: number[];
}

interface FormModalProps {
  issuedKey: IssuedKey | null;
  groups: TokenGroup[];
  onClose: () => void;
  /** 创建成功后把带明文的响应交给父组件展示。 */
  onCreated?: (created: CreatedKey) => void;
  onSaved: () => void;
}

function KeyFormModal({ issuedKey, groups, onClose, onCreated, onSaved }: FormModalProps) {
  const { run, busy } = useAction();
  const editing = issuedKey !== null;
  return (
    <Modal
      {...FORM_MODAL_PROPS}
      open
      width={520}
      title={editing ? `编辑对外 Key ${issuedKey.name}` : '创建对外 Key'}
      onCancel={onClose}
      footer={
        <Space>
          <Button onClick={onClose}>取消</Button>
          <Button type="primary" htmlType="submit" form="key-form" loading={busy}>
            {editing ? '保存' : '创建'}
          </Button>
        </Space>
      }
    >
      <Form<FormValues>
        id="key-form"
        layout="vertical"
        initialValues={
          editing
            ? {
                name: issuedKey.name,
                expiresAt: issuedKey.expiresAt === null ? null : dayjs(issuedKey.expiresAt),
                groupIds: issuedKey.groups.map((g) => g.id),
              }
            : { groupIds: [] }
        }
        onFinish={async (values) => {
          const input = {
            name: values.name.trim(),
            expiresAt: values.expiresAt ? values.expiresAt.valueOf() : null,
            groupIds: values.groupIds,
          };
          if (editing) {
            const ok = await run(() => api.patchKey(issuedKey.id, input), '已保存');
            if (ok) {
              onSaved();
              onClose();
            }
            return;
          }
          let created: CreatedKey | null = null;
          const ok = await run(async () => {
            created = await api.createKey(input);
          });
          if (ok && created) {
            onSaved();
            onCreated?.(created);
            onClose();
          }
        }}
      >
        <Form.Item
          name="name"
          label="名称"
          extra="用来分辨这是给哪个 agent、哪个项目用的"
          rules={[{ required: true, message: '请填写名称' }]}
        >
          <Input maxLength={64} placeholder="例如 我的 Claude Code" />
        </Form.Item>
        <Form.Item
          name="groupIds"
          label="绑定的 Token组"
          extra="这个 Key 能调用哪些 Token组（对外各是一个模型名）。"
          rules={[{ required: true, type: 'array', min: 1, message: '至少绑定一个 Token组' }]}
        >
          <Select
            mode="multiple"
            placeholder="选择 Token组"
            options={groups.map((g) => ({ value: g.id, label: g.modelName }))}
          />
        </Form.Item>
        <Form.Item name="expiresAt" label="过期时间" extra="留空表示不过期">
          <DatePicker showTime style={{ width: '100%' }} />
        </Form.Item>
      </Form>
    </Modal>
  );
}

export default function Keys() {
  const { run } = useAction();
  const keys = useResource(() => api.listKeys());
  const groups = useResource(() => api.listGroups(), []);
  const [editing, setEditing] = useState<IssuedKey | null | undefined>(undefined);
  const [created, setCreated] = useState<CreatedKey | null>(null);
  const [connect, setConnect] = useState<IssuedKey | null>(null);

  const filtered = useCollection(keys.data ?? [], '搜索 Key 名称、掩码或 Token组', (k) => [
    k.name,
    k.keyHint,
    KEY_STATUS_LABEL[k.status],
    ...k.groups.map((g) => g.modelName),
  ]);
  const columns: ColumnsType<IssuedKey> = [
    {
      title: '名称',
      dataIndex: 'name',
      key: 'name',
      render: (_, row) => (
        <div>
          <Typography.Text strong>{row.name}</Typography.Text>
          <div className="mono">
            <Typography.Text type="secondary">{row.keyHint}</Typography.Text>
          </div>
          <div>
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              最近使用 {fmtTime(row.lastUsedAt)}
            </Typography.Text>
          </div>
        </div>
      ),
    },
    {
      title: '状态',
      dataIndex: 'status',
      key: 'status',
      width: 90,
      render: (_, row) => <Tag color={STATUS_COLOR[row.status]}>{KEY_STATUS_LABEL[row.status] ?? row.status}</Tag>,
    },
    {
      title: '绑定的 Token组',
      key: 'groups',
      render: (_, row) => (
        <Space size={4} wrap>
          {row.groups.map((g) => (
            <Tag key={g.id}>{g.modelName}</Tag>
          ))}
        </Space>
      ),
    },
    {
      title: '阈值',
      key: 'thresholds',
      width: 210,
      render: (_, row) =>
        row.thresholds.length === 0 ? (
          <Typography.Text type="secondary">无</Typography.Text>
        ) : (
          <Space direction="vertical" size={0}>
            {row.thresholds.map((t) => (
              <ThresholdBar key={t.id} threshold={t} />
            ))}
          </Space>
        ),
    },
    {
      title: '过期时间',
      dataIndex: 'expiresAt',
      key: 'expiresAt',
      width: 170,
      render: (_, row) =>
        row.expiresAt === null ? (
          <Typography.Text type="secondary">不过期</Typography.Text>
        ) : row.expiresAt < Date.now() ? (
          <Typography.Text type="danger">{fmtTime(row.expiresAt)}（已过期）</Typography.Text>
        ) : (
          fmtTime(row.expiresAt)
        ),
    },
    {
      title: '操作',
      key: 'actions',
      width: 260,
      render: (_, row) => (
        <Space direction="vertical" size={2}>
          <Space size={0} wrap>
            <Button type="link" size="small" onClick={() => setConnect(row)}>
              接入方式
            </Button>
            <Button
              type="link"
              size="small"
              disabled={row.status === 'revoked'}
              onClick={() =>
                run(
                  () => (row.status === 'active' ? api.disableKey(row.id) : api.enableKey(row.id)),
                  row.status === 'active' ? '已停用' : '已启用',
                )
              }
            >
              {row.status === 'active' ? '停用' : '启用'}
            </Button>
            <Button type="link" size="small" disabled={row.status === 'revoked'} onClick={() => setEditing(row)}>
              编辑
            </Button>
            <Popconfirm
              title="吊销这个 Key"
              description="吊销后不可恢复，使用它的 agent 会立即无法调用。"
              okText="吊销"
              okButtonProps={{ danger: true }}
              disabled={row.status === 'revoked'}
              onConfirm={() => run(() => api.revokeKey(row.id), '已吊销')}
            >
              <Button type="link" size="small" danger disabled={row.status === 'revoked'}>
                吊销
              </Button>
            </Popconfirm>
            <Popconfirm
              title="删除这个 Key"
              description="删除后它的调用记录仍会保留。"
              okText="删除"
              okButtonProps={{ danger: true }}
              onConfirm={() => run(() => api.deleteKey(row.id), '已删除')}
            >
              <Button type="link" size="small" danger>
                删除
              </Button>
            </Popconfirm>
          </Space>
          <Space size={10} wrap>
            <Link to={`/calls?keyId=${row.id}`}>调用日志</Link>
            <Link to={`/events?objectType=key&objectId=${row.id}`}>事件</Link>
            <Link to={`/thresholds?ownerType=issued_key&ownerId=${row.id}&new=1`}>添加阈值</Link>
          </Space>
        </Space>
      ),
    },
  ];

  return (
    <div>
      <PageTitle
        title="对外 Key"
        hint="网关签发给 agent 的访问凭据。完整明文只在创建时显示一次，之后只显示掩码。"
        extra={
          <Button type="primary" onClick={() => setEditing(null)} disabled={(groups.data?.length ?? 0) === 0}>
            创建对外 Key
          </Button>
        }
      />
      {keys.error && <Typography.Text type="danger">无法读取对外 Key：{keys.error}</Typography.Text>}
      {filtered.tools}
      {groups.error && <Typography.Text type="danger">无法读取 Token组：{groups.error}</Typography.Text>}
      {groups.data?.length === 0 && (
        <p className="setup-hint">
          签发 Key 前请先配置可绑定的模型。<Link to="/groups">前往创建 Token组</Link>
        </p>
      )}
      <Table<IssuedKey>
        scroll={{ x: 900 }}
        rowKey="id"
        columns={columns}
        dataSource={filtered.matches}
        loading={keys.loading}
        pagination={false}
        locale={{
          emptyText: filtered.empty ?? <Typography.Text type="secondary">还没有对外 Key。</Typography.Text>,
        }}
      />
      {editing !== undefined && (
        <KeyFormModal
          issuedKey={editing}
          groups={groups.data ?? []}
          onClose={() => setEditing(undefined)}
          onCreated={setCreated}
          onSaved={keys.refresh}
        />
      )}
      {/* 关掉就直接卸载整个弹层（不留关闭动画）：明文必须立刻离开页面，而不是藏在一个看不见的节点里。 */}
      {created !== null && (
        <Modal
          open
          title="Key 已创建"
          onCancel={() => setCreated(null)}
          footer={
            <Button type="primary" onClick={() => setCreated(null)}>
              我已保存
            </Button>
          }
          width={640}
        >
          <Alert
            type="warning"
            showIcon
            message="请现在复制并妥善保存"
            description="这是唯一一次显示完整 Key。关闭后只会显示掩码，丢了只能重新创建。"
            style={{ marginBottom: 12 }}
          />
          <Space.Compact style={{ width: '100%', marginBottom: 12 }}>
            <Input readOnly className="mono" value={created.key} />
            <CopyButton text={created.key} />
          </Space.Compact>
          <KeyConnectInfo issuedKey={created} secret={created.key} />
        </Modal>
      )}
      <Modal
        open={connect !== null}
        title={`接入方式 ${connect?.name ?? ''}`}
        onCancel={() => setConnect(null)}
        footer={null}
        width={640}
      >
        {connect && <KeyConnectInfo issuedKey={connect} />}
      </Modal>
      <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginTop: 12 }}>
        给 Key 设置调用次数的阈值，例如「每天 100 次」，在「阈值」页面添加。
      </Typography.Paragraph>
    </div>
  );
}
