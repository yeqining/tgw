// 一个已登记 agent 的卡片：状态、Key 掩码与接入地址、并发占用、两档配置与操作
//（规格 FR-104 到 FR-108、FR-133、FR-146；契约 dashboard-api.md 2.2、2.4）。
// 卡片只负责展示与收集操作意图；写操作一律经回调交给父组件执行。

import { Alert, Button, Card, Descriptions, Popconfirm, Space, Tag, Typography } from 'antd';
import type { AgentProfile, AgentTier } from '../api/types';
import { fmtNumber } from '../lib/format';
import { TokenCount } from './TokenCount';

export const AGENT_KIND_LABEL: Record<AgentProfile['kind'], string> = {
  'claude-code': 'Claude Code',
  codex: 'Codex',
  openworker: 'OpenWorker（受管）',
};

export const SELF_TEST_LABEL: Record<string, { label: string; color: string }> = {
  ok: { label: '自检通过', color: 'green' },
  missing: { label: '缺少发行文件', color: 'red' },
  incompatible: { label: '版本不兼容', color: 'orange' },
  failed: { label: '自检失败', color: 'red' },
};

export type TierName = 'main' | 'subagent';

interface Props {
  agent: AgentProfile;
  /** 没有任何 token group 时不能启用（按钮灰掉，页面顶部另有引导）。 */
  canEnable: boolean;
  /** 写操作执行期间禁用按钮。 */
  busy: boolean;
  onChange: () => void;
  onEnable: (agent: AgentProfile) => void;
  onStop: (agent: AgentProfile) => void;
  onDelete: (agent: AgentProfile) => void;
  onParams: (agent: AgentProfile) => void;
  onTier: (agent: AgentProfile, tier: TierName) => void;
  onClearSubagent: (agent: AgentProfile) => void;
}

export function AgentCard({
  agent,
  canEnable,
  busy,
  onEnable,
  onStop,
  onDelete,
  onParams,
  onTier,
  onClearSubagent,
}: Props) {
  const enabled = agent.enabled;
  const managed = agent.kind === 'openworker';
  const selfTest = agent.managed?.selfTest;
  const enableBlocked = managed && selfTest !== undefined && selfTest !== 'ok';
  return (
    <Card
      className="agent-tile"
      size="small"
      title={
        <Space size={8} wrap>
          <Typography.Text strong>{agent.name}</Typography.Text>
          <Tag>{AGENT_KIND_LABEL[agent.kind] ?? agent.kind}</Tag>
          <Typography.Text type="secondary">{`v${agent.version || '—'}`}</Typography.Text>
          {enabled ? <Tag color="green">已启用</Tag> : <Tag>未启用</Tag>}
        </Space>
      }
      extra={
        <Space size={0} wrap>
          {enabled ? (
            <Popconfirm
              title="停用这个 agent"
              description="TGW 会先暂停它正在执行的任务（之后可以继续），再吊销它的 Key。"
              okText="确认停用"
              onConfirm={() => onStop(agent)}
            >
              <Button type="link" size="small" disabled={busy}>
                停用
              </Button>
            </Popconfirm>
          ) : (
            <Button
              type="link"
              size="small"
              disabled={!canEnable || busy || enableBlocked}
              title={enableBlocked ? '引擎自检未通过，不能启用' : undefined}
              onClick={() => onEnable(agent)}
            >
              启用
            </Button>
          )}
          <Button type="link" size="small" onClick={() => onParams(agent)}>
            参数
          </Button>
          <Popconfirm
            title="删除这个 agent 的登记"
            description="删除后需要重新扫描才能再登记。"
            okText="确认删除"
            okButtonProps={{ danger: true }}
            onConfirm={() => onDelete(agent)}
          >
            <Button type="link" size="small" danger disabled={enabled || busy}>
              删除
            </Button>
          </Popconfirm>
        </Space>
      }
    >
      <Descriptions
        size="small"
        column={1}
        items={[
          ...(managed
            ? [
                {
                  key: 'selfTest',
                  label: '引擎自检',
                  children: (
                    <Space size={6} wrap>
                      <Tag color={SELF_TEST_LABEL[selfTest ?? '']?.color ?? 'default'}>
                        {SELF_TEST_LABEL[selfTest ?? '']?.label ?? selfTest ?? '未检测'}
                      </Tag>
                      {agent.managed?.reason && <span style={{ fontSize: 12 }}>{agent.managed.reason}</span>}
                    </Space>
                  ),
                },
                {
                  key: 'protocol',
                  label: '受管协议',
                  children: agent.managed ? `第 ${agent.managed.protocol} 版` : '—',
                },
                {
                  key: 'caps',
                  label: '能力',
                  children: agent.managed?.capabilities?.length ? (
                    <Space size={4} wrap>
                      {agent.managed.capabilities.map((c) => (
                        <Tag key={c} style={{ margin: 0 }}>
                          {c}
                        </Tag>
                      ))}
                    </Space>
                  ) : (
                    '—'
                  ),
                },
              ]
            : [
                {
                  key: 'exe',
                  label: '可执行文件',
                  children: (
                    <Typography.Text className="mono" style={{ fontSize: 12 }} copyable={{ text: agent.exePath }}>
                      {agent.exePath || '—'}
                    </Typography.Text>
                  ),
                },
              ]),
          ...(enabled
            ? [
                { key: 'url', label: '接入地址', children: <code>{agent.baseUrl}</code> },
                {
                  key: 'key',
                  label: 'Key 掩码',
                  children: agent.key ? (
                    <Space size={6}>
                      <code>{agent.key.hint}</code>
                      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                        （名称 {agent.key.name}）
                      </Typography.Text>
                    </Space>
                  ) : (
                    '—'
                  ),
                },
                {
                  key: 'conc',
                  label: '并发占用',
                  children: (
                    <span>
                      {agent.runningCount}
                      {agent.maxConcurrent === null ? '（不限）' : ` / ${agent.maxConcurrent}`}
                    </span>
                  ),
                },
              ]
            : []),
          ...(managed && !enabled
            ? [
                {
                  key: 'concLimit',
                  label: '并发上限',
                  children: agent.maxConcurrent === null ? '不限' : agent.maxConcurrent,
                },
              ]
            : []),
          ...(!managed && agent.cmdTemplate
            ? [{ key: 'cmd', label: '命令行模板', children: <code>{agent.cmdTemplate}</code> }]
            : []),
          ...(agent.maxRunMs !== null
            ? [{ key: 'maxRun', label: '最长运行', children: `${fmtNumber(agent.maxRunMs)} 毫秒` }]
            : managed
              ? [{ key: 'maxRun', label: '最长运行', children: '不限时' }]
              : []),
        ]}
      />

      {managed && selfTest !== undefined && selfTest !== 'ok' && (
        <Alert
          type="error"
          showIcon
          style={{ marginTop: 8 }}
          message={`引擎自检未通过：${SELF_TEST_LABEL[selfTest]?.label ?? selfTest}`}
          description={
            <>
              {agent.managed?.reason || '受管引擎不可用。'}
              <div>
                修复：请使用同一个完整发行包（含 tgw-openworker、openworker-harness 与 openworker-manifest.json），
                重新部署后到「agent」页点击「扫描本机」；自检通过后才能登记与启用。
              </div>
            </>
          }
        />
      )}

      {managed ? (
        <>
          <Typography.Paragraph type="secondary" style={{ fontSize: 12, margin: '12px 0 8px' }}>
            主配置使用所选 token group 的模型名。受管引擎不支持子 agent 配置与命令行模板。
          </Typography.Paragraph>
          <Space size={16} align="start" wrap>
            <TierBox
              title="主配置"
              hint="受管引擎使用"
              tier={agent.main}
              disabled={!enabled}
              actionLabel={agent.main ? '更换' : '设置'}
              onAction={() => onTier(agent, 'main')}
            />
          </Space>
        </>
      ) : (
        <>
          {/* 两档配置并排。上方写明两档共用同一个 Key，靠模型名分流。 */}
          <Typography.Paragraph type="secondary" style={{ fontSize: 12, margin: '12px 0 8px' }}>
            两档共用同一个 Key，靠模型名分流：父 agent 用主配置的模型名，子 agent 用子 agent 配置的模型名。
          </Typography.Paragraph>
          <Space size={16} align="start" wrap>
            <TierBox
              title="主配置"
              hint="父 agent 使用"
              tier={agent.main}
              disabled={!enabled}
              actionLabel={agent.main ? '更换' : '设置'}
              onAction={() => onTier(agent, 'main')}
            />
            {agent.supportsSubagent ? (
              <TierBox
                title="子 agent 配置"
                hint="由 Agent 工具派生的子 agent 使用"
                tier={agent.subagent}
                disabled={!enabled}
                emptyText="未配置，子 agent 与父 agent 用同一个组"
                actionLabel={agent.subagent ? '更换' : '设置'}
                onAction={() => onTier(agent, 'subagent')}
                onClear={agent.subagent ? () => onClearSubagent(agent) : undefined}
              />
            ) : (
              <TierBox title="子 agent 配置" hint="由 Agent 工具派生的子 agent 使用" tier={null} unsupported />
            )}
          </Space>
        </>
      )}
    </Card>
  );
}

interface TierBoxProps {
  title: string;
  hint: string;
  tier: AgentTier | null;
  /** agent 未启用：整档灰掉，不提供操作。 */
  disabled?: boolean;
  /** 这种 agent 不支持子 agent 配置（Codex）：灰掉并写明原因，不提供设置入口。 */
  unsupported?: boolean;
  emptyText?: string;
  actionLabel?: string;
  onAction?: () => void;
  onClear?: () => void;
}

function TierBox({
  title,
  hint,
  tier,
  disabled,
  unsupported,
  emptyText,
  actionLabel,
  onAction,
  onClear,
}: TierBoxProps) {
  const dim = unsupported || disabled;
  return (
    <div
      style={{
        flex: '1 1 240px',
        minWidth: 240,
        border: '1px solid #f0f0f0',
        borderRadius: 6,
        padding: '8px 12px',
        opacity: dim ? 0.55 : 1,
        display: 'flex',
        flexDirection: 'column',
        gap: 4,
      }}
    >
      <Space size={6} wrap>
        <Typography.Text strong>{title}</Typography.Text>
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          {hint}
        </Typography.Text>
      </Space>
      {unsupported ? (
        <Typography.Text type="secondary">这种 agent 不支持子 agent 配置</Typography.Text>
      ) : tier === null ? (
        <Typography.Text type="secondary">{emptyText ?? '未设置'}</Typography.Text>
      ) : (
        <Space direction="vertical" size={0}>
          <span>
            Token组：<Typography.Text strong>{tier.groupLabel}</Typography.Text>
          </span>
          <span>
            模型名：<code>{tier.modelName}</code>
          </span>
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            累计 {fmtNumber(tier.usage.requests)} 次 · 输入 <TokenCount value={tier.usage.inputTokens} /> · 输出{' '}
            <TokenCount value={tier.usage.outputTokens} /> Token
          </Typography.Text>
        </Space>
      )}
      {!unsupported && !disabled && (
        <Space size={0}>
          <Button type="link" size="small" style={{ padding: 0 }} onClick={onAction}>
            {actionLabel}
          </Button>
          {onClear && (
            <Popconfirm
              title="清除子 agent 配置"
              description="之后启动的执行里，子 agent 回到使用主配置的模型。"
              okText="确认清除"
              onConfirm={onClear}
            >
              <Button type="link" size="small">
                清除
              </Button>
            </Popconfirm>
          )}
        </Space>
      )}
    </div>
  );
}
