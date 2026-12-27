// agent 页的三个对话框：启用、设置某一档的 token group、修改启动参数。
// 写操作的错误（group_unchanged、subagent_unsupported 等）直接显示服务端的 error.message（契约 2.3、2.4）。

import { Alert, Button, Checkbox, Form, Input, InputNumber, Modal, Select, Space, Typography } from 'antd';
import { useState } from 'react';
import { ApiError, api } from '../api';
import type { AgentEnabled, AgentProfile, GroupChoice, TokenGroup } from '../api/types';
import { errorMessage } from '../api/client';
import { CopyButton } from './KeyConnectInfo';
import { SELF_TEST_LABEL } from './AgentCard';
import type { TierName } from './AgentCard';
import { FORM_MODAL_PROPS } from '../lib/formModal';
// ---------------------------------------------------------------------------
// 启用
// ---------------------------------------------------------------------------

const UNATTENDED_RISK =
  'agent 将跳过它自身的权限确认，在你的工作目录里读写文件、执行命令。只在你能接受这种运行方式的任务上启用。';

export function EnableAgentDialog({
  agent,
  groups,
  onClose,
  onDone,
}: {
  agent: AgentProfile;
  groups: TokenGroup[];
  onClose: () => void;
  /** 启用成功、使用者关掉明文展示之后调用（刷新列表）。 */
  onDone: () => void;
}) {
  const [picked, setPicked] = useState<number | null>(null);
  const [acked, setAcked] = useState(false);
  const [managedAcked, setManagedAcked] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<{ message: string; groups?: GroupChoice[] } | null>(null);
  const [enabled, setEnabled] = useState<AgentEnabled | null>(null);

  const managed = agent.kind === 'openworker';
  const selfTest = agent.managed?.selfTest;
  const selfTestOk = !managed || selfTest === 'ok';
  const ready = picked !== null && acked && (!managed || (managedAcked && selfTestOk));

  const submit = async () => {
    if (picked === null) return;
    setBusy(true);
    setError(null);
    try {
      setEnabled(
        await api.enable(agent.id, {
          ackUnattended: true,
          mainGroupId: picked,
          ...(managed ? { ackManagedRisk: true } : {}),
        }),
      );
    } catch (err) {
      // group_invalid 时服务端附带了可用的 token group，列出来让使用者直接看到能选什么
      setError(err instanceof ApiError ? { message: err.message, groups: err.groups } : { message: errorMessage(err) });
    } finally {
      setBusy(false);
    }
  };

  // 启用成功：展示一次 Key 明文。关掉就直接卸载（不留关闭动画），明文必须立刻离开页面。
  if (enabled) {
    return (
      <Modal
        open
        title="agent 已启用"
        onCancel={() => {
          onDone();
          onClose();
        }}
        footer={
          <Button
            type="primary"
            onClick={() => {
              onDone();
              onClose();
            }}
          >
            我已保存
          </Button>
        }
        width={640}
      >
        <Alert
          type="warning"
          showIcon
          message="请现在复制并妥善保存"
          description="这是唯一一次显示完整的 Key。之后只会显示掩码。你不需要把它填到任何地方——TGW 启动 agent 时会自己注入。"
          style={{ marginBottom: 12 }}
        />
        <Space.Compact style={{ width: '100%', marginBottom: 12 }}>
          <Input readOnly className="mono" value={enabled.keyPlaintext} />
          <CopyButton text={enabled.keyPlaintext} />
        </Space.Compact>
        <Typography.Paragraph type="secondary" style={{ marginBottom: 0 }}>
          接入地址 <code>{enabled.baseUrl}</code>；Key 掩码 <code>{enabled.keyHint}</code>。
        </Typography.Paragraph>
      </Modal>
    );
  }

  return (
    <Modal
      open
      title={`启用 ${agent.name}`}
      onCancel={onClose}
      footer={
        <Space>
          <Button onClick={onClose}>取消</Button>
          <Button type="primary" loading={busy} disabled={!ready} onClick={submit}>
            确认启用
          </Button>
        </Space>
      }
      width={560}
    >
      <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
        <div>
          <label htmlFor="agent-enable-main-group">主配置的 Token组</label>
          <Select
            id="agent-enable-main-group"
            style={{ width: '100%', marginTop: 4 }}
            placeholder="选择父 agent 使用的 token group"
            value={picked ?? undefined}
            onChange={(v) => setPicked(v)}
            options={groups.map((g) => ({ value: g.id, label: g.modelName }))}
          />
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            父 agent 的请求用这个组的模型名。启用后可以再设置子 agent 配置，让它走另一个组。
          </Typography.Text>
        </div>
        <Alert type="warning" showIcon message="无人值守运行的风险" description={UNATTENDED_RISK} />
        {managed && (
          <>
            {!selfTestOk && (
              <Alert
                type="error"
                showIcon
                message={`引擎自检未通过：${SELF_TEST_LABEL[selfTest ?? '']?.label ?? selfTest ?? '未检测'}`}
                description={
                  <>
                    {agent.managed?.reason || '受管引擎当前不可用，不能启用。'}
                    <div>修复：请使用同一个完整发行包重新部署后，到「agent」页重新扫描；自检通过后才能启用。</div>
                  </>
                }
              />
            )}
            <Alert
              type="warning"
              showIcon
              message="受管引擎（OpenWorker）的风险"
              description="引擎能读取任务指定的目录；选中的内容会经本网关送往上游模型并消耗费用；它会在授权范围内写入文件（未预授权的写入仍会暂停等你逐次批准）；调试检查会在本机临时副本上以本机用户权限运行项目代码。"
            />
          </>
        )}
        <Checkbox checked={acked} onChange={(e) => setAcked(e.target.checked)}>
          我已了解上述风险，确认启用
        </Checkbox>
        {managed && (
          <Checkbox checked={managedAcked} onChange={(e) => setManagedAcked(e.target.checked)}>
            我已了解受管引擎的读取、上游传输、写入与费用风险
          </Checkbox>
        )}
        {error && (
          <Alert
            type="error"
            showIcon
            message={error.message}
            description={
              error.groups && error.groups.length > 0 ? (
                <span>当前可用的 Token组：{error.groups.map((g) => g.label).join('、')}</span>
              ) : undefined
            }
          />
        )}
      </div>
    </Modal>
  );
}

// ---------------------------------------------------------------------------
// 设置 / 更换某一档
// ---------------------------------------------------------------------------

const TIER_TITLE: Record<TierName, string> = { main: '主配置', subagent: '子 agent 配置' };

export function TierDialog({
  agent,
  tier,
  groups,
  onClose,
  onSaved,
}: {
  agent: AgentProfile;
  tier: TierName;
  groups: TokenGroup[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const current = tier === 'main' ? agent.main : agent.subagent;
  const other = tier === 'main' ? agent.subagent : agent.main;
  const [picked, setPicked] = useState<number | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const ready = picked !== null && picked !== (current?.groupId ?? null);

  const submit = async () => {
    if (picked === null) return;
    setBusy(true);
    setError(null);
    try {
      if (tier === 'main') await api.setMainGroup(agent.id, picked);
      else await api.setSubagent(agent.id, picked);
      onSaved();
      onClose();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal
      {...FORM_MODAL_PROPS}
      open
      title={`${current ? '更换' : '设置'} ${agent.name} 的${TIER_TITLE[tier]}`}
      onCancel={onClose}
      footer={
        <Space>
          <Button onClick={onClose}>取消</Button>
          <Button type="primary" loading={busy} disabled={!ready} onClick={submit}>
            保存
          </Button>
        </Space>
      }
      width={520}
    >
      <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
        <label htmlFor="agent-tier-group">{TIER_TITLE[tier]}的 Token组</label>
        <Select
          id="agent-tier-group"
          style={{ width: '100%' }}
          placeholder="选择 token group"
          value={picked ?? undefined}
          onChange={(v) => setPicked(v)}
          options={groups.map((g) => ({
            value: g.id,
            label: g.modelName,
            // 与另一档相同的组没有意义（服务端也会以 group_unchanged 拒绝），在这里就灰掉
            disabled: other !== null && other.groupId === g.id,
          }))}
        />
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          只改这一档绑定的 token group，Key 不变，正在执行的任务不受影响。
        </Typography.Text>
        {error && <Alert type="error" showIcon message={error} />}
      </div>
    </Modal>
  );
}

// ---------------------------------------------------------------------------
// 修改启动参数
// ---------------------------------------------------------------------------

interface ParamsValues {
  maxRunMs: number | null;
  maxConcurrent: number | null;
  cmdTemplate: string;
}

export function ParamsDialog({
  agent,
  onClose,
  onSaved,
}: {
  agent: AgentProfile;
  onClose: () => void;
  onSaved: () => void;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const managed = agent.kind === 'openworker';
  return (
    <Modal
      {...FORM_MODAL_PROPS}
      open
      title={`${agent.name} 的启动参数`}
      onCancel={onClose}
      footer={
        <Space>
          <Button onClick={onClose}>取消</Button>
          <Button type="primary" htmlType="submit" form="agent-params-form" loading={busy}>
            保存
          </Button>
        </Space>
      }
      width={520}
    >
      <Form<ParamsValues>
        id="agent-params-form"
        layout="vertical"
        initialValues={{
          maxRunMs: agent.maxRunMs,
          maxConcurrent: agent.maxConcurrent,
          cmdTemplate: agent.cmdTemplate,
        }}
        onFinish={async (v) => {
          setBusy(true);
          setError(null);
          try {
            await api.patch(
              agent.id,
              managed
                ? { maxRunMs: v.maxRunMs, maxConcurrent: v.maxConcurrent }
                : {
                    maxRunMs: v.maxRunMs,
                    maxConcurrent: v.maxConcurrent,
                    cmdTemplate: v.cmdTemplate.trim(),
                  },
            );
            onSaved();
            onClose();
          } catch (err) {
            setError(errorMessage(err));
          } finally {
            setBusy(false);
          }
        }}
      >
        <Form.Item
          name="maxRunMs"
          label="最长运行时长（毫秒）"
          extra="超过这个时长 TGW 会终止这次执行并判为失败。留空表示不限。"
        >
          <InputNumber style={{ width: '100%' }} min={1000} step={1000} />
        </Form.Item>
        <Form.Item name="maxConcurrent" label="并发上限" extra="这个 agent 同时执行的任务数上限。留空表示不限。">
          <InputNumber style={{ width: '100%' }} min={1} />
        </Form.Item>
        {!managed && (
          <Form.Item name="cmdTemplate" label="命令行模板" extra="覆盖 TGW 默认的启动方式。留空用默认。">
            <Input className="mono" placeholder="例如 my-claude --fast" />
          </Form.Item>
        )}
        {managed && (
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            受管引擎由 TGW 按固定的命令行启动，不接受命令模板与子 agent 配置。
          </Typography.Text>
        )}
        {error && <Alert type="error" showIcon message={error} style={{ marginBottom: 0 }} />}
      </Form>
    </Modal>
  );
}
