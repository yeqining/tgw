// 提交预览摘要（006 契约 t510.md 第 2 节）：展示实际 agent、项目或工作目录、规范、读写与免批边界、
// 必交物、调试检查、正式验收、预算和可能等待的操作。只展示服务端 /api/tasks/preview 的返回值。

import { Alert, Descriptions, Space, Tag, Typography } from 'antd';
import type { AgentProfile, CheckPreset, ContextPreview, PreviewResult } from '../api/types';
import { modeNames } from './AcceptanceFields';
import { executionLabel, policySummary, scopeLabel } from '../lib/execution';
import { fmtBytes } from '../lib/format';

interface Props {
  preview: PreviewResult;
  agents?: AgentProfile[];
  presets?: CheckPreset[];
  projectName?: string | null;
  cwd?: string | null;
  specLabel?: string | null;
  draftTitles?: Record<number, string>;
}

function listText(items?: string[], empty = '无'): string {
  return items && items.length ? items.join('、') : empty;
}

function serviceText(svc?: { origin: string; model: string } | null): string {
  return svc ? `${svc.origin}（${svc.model}）` : '未配置';
}

/** 预览里的资料范围（t511 第 2.4 节）：附件版本与脱敏服务地址，不含正文、路径与凭据。 */
function ContextPreviewRow({ context }: { context?: ContextPreview | null }) {
  const atts = context?.attachments ?? [];
  const k = context?.knowledge;
  if (!context || (!atts.length && !k?.enabled)) {
    return <span style={{ fontSize: 12 }}>无资料授权（未选择附件，未开启知识库）</span>;
  }
  return (
    <Space direction="vertical" size={2} style={{ fontSize: 12, wordBreak: 'break-word' }}>
      <span>
        附件：
        {atts.length
          ? atts.map((a) => `#${a.id} ${a.name}（${fmtBytes(a.size)}，版本 ${a.version.slice(0, 12)}…）`).join('、')
          : '无'}
      </span>
      <span>
        知识库检索：
        {k?.enabled
          ? `已开启（${(k.scopes ?? []).map(scopeLabel).join('、') || '本项目、全局'}）· 嵌入 ${serviceText(k.embedding)} · 重排 ${serviceText(k.rerank)}`
          : '未开启'}
      </span>
    </Space>
  );
}

export function ExecutionPreviewSummary({
  preview,
  agents = [],
  presets = [],
  projectName,
  cwd,
  specLabel,
  draftTitles,
}: Props) {
  const agent = agents.find((a) => a.id === preview.agentId);
  const agentText = agent ? `${agent.name}（${agent.kind}）` : `#${preview.agentId}`;
  const p = preview.execution;
  const checks = preview.debugChecks ?? [];
  const plan = preview.acceptance;
  const checkNames = (plan?.checkIds ?? []).map((id) => presets.find((preset) => preset.id === id)?.name ?? `#${id}`);
  const dependsOn = preview.dependsOn ?? [];
  return (
    <section aria-label="执行预览摘要" className="exec-preview">
      <Descriptions
        size="small"
        bordered
        column={1}
        items={[
          {
            key: 'agent',
            label: '最终 agent',
            children: (
              <Space size={6} wrap>
                <Typography.Text strong>{agentText}</Typography.Text>
                <Tag>{preview.source === 'draft' ? '草稿' : '普通任务'}</Tag>
              </Space>
            ),
          },
          {
            key: 'where',
            label: '项目与工作目录',
            children: (
              <span style={{ wordBreak: 'break-word' }}>
                {projectName ? `${projectName} · ` : ''}
                <span className="mono">{cwd || '（由服务端解析）'}</span>
                {specLabel ? ` · 规范：${specLabel}` : ''}
              </span>
            ),
          },
          {
            key: 'summary',
            label: '范围摘要',
            children: <span style={{ wordBreak: 'break-word' }}>{policySummary(p)}</span>,
          },
          {
            key: 'context',
            label: '资料授权',
            children: <ContextPreviewRow context={preview.context} />,
          },
          {
            key: 'roots',
            label: '读写与免批边界',
            children: (
              <Space direction="vertical" size={2} style={{ fontSize: 12 }}>
                <span>可读目录：{listText(p?.readRoots, '无（关闭读取）')}</span>
                <span>可写目录：{listText(p?.writeRoots, '无（关闭写入）')}</span>
                <span>免批新建：{listText(p?.createRoots, '无')}</span>
                <span>免批修改：{listText(p?.modifyRoots, '无')}</span>
              </Space>
            ),
          },
          {
            key: 'required',
            label: '必交文件',
            children: p?.requiredFiles?.length ? (
              <Space direction="vertical" size={2}>
                {p.requiredFiles.map((f, i) => (
                  <span key={i} className="mono" style={{ wordBreak: 'break-word' }}>
                    {f.path}（{executionLabel(f.change)}）
                  </span>
                ))}
              </Space>
            ) : (
              '无必交文件（例如分析任务）'
            ),
          },
          {
            key: 'debug',
            label: '调试检查',
            children: checks.length ? (
              <Space direction="vertical" size={4} style={{ width: '100%' }}>
                {checks.map((c) => (
                  <div key={c.id} style={{ fontSize: 12, wordBreak: 'break-word' }}>
                    <Typography.Text strong>{c.name}</Typography.Text>
                    <div className="mono">
                      {c.program} {c.args?.join(' ') || ''} · 超时 {c.timeoutSec} 秒
                    </div>
                    <div>
                      固定输入：{listText(c.protected, '未声明')}；可变输入：{listText(c.mutable, '未声明')}
                    </div>
                  </div>
                ))}
              </Space>
            ) : (
              '未选择（默认没有调试授权）'
            ),
          },
          {
            key: 'acceptance',
            label: '正式验收',
            children: plan ? (
              <Space direction="vertical" size={2}>
                <span>
                  {modeNames[plan.mode]}
                  {checkNames.length ? ` · 检查：${checkNames.join('、')}` : ''}
                </span>
                {plan.criteria?.map((c, i) => (
                  <span key={i} style={{ fontSize: 12 }}>
                    {i + 1}. {c}
                  </span>
                ))}
              </Space>
            ) : (
              '未指定验收方案'
            ),
          },
          {
            key: 'budget',
            label: '预算',
            children: `模型 ${preview.budget.model} / 工具 ${preview.budget.tool} / 调试 ${preview.budget.debug}`,
          },
          ...(preview.source === 'draft'
            ? [
                {
                  key: 'dependsOn',
                  label: '前置草稿',
                  children: dependsOn.length ? dependsOn.map((id) => draftTitles?.[id] ?? `#${id}`).join('、') : '无',
                },
              ]
            : []),
          {
            key: 'waits',
            label: '可能等待的操作',
            children: (
              <span style={{ fontSize: 12 }}>
                未预授权的写入会在写前逐一等待你批准；预算耗尽、现场结果不明或安全检查失败时也会暂停等待处理。
              </span>
            ),
          },
          ...(preview.policyDigest
            ? [
                {
                  key: 'digest',
                  label: '预览摘要',
                  children: (
                    <Typography.Text type="secondary" className="mono" copyable={{ text: preview.policyDigest }}>
                      {preview.policyDigest.slice(0, 24)}…
                    </Typography.Text>
                  ),
                },
              ]
            : []),
        ]}
      />
      {!!preview.warnings?.length && (
        <Alert
          type="warning"
          showIcon
          style={{ marginTop: 8 }}
          message="预览提示"
          description={
            <ul style={{ margin: 0, paddingLeft: 18 }}>
              {preview.warnings.map((w, i) => (
                <li key={i}>{w}</li>
              ))}
            </ul>
          }
        />
      )}
    </section>
  );
}
