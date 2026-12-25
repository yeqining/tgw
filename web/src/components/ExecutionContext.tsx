// 受管任务的「资料」分区（006 契约 t511.md 第 4 节）：
// 展示当前资料授权范围与跨轮的资料工具回执（按轮、含实际结果与定位信息）。
// 来源只给定位与当前可用性，不回显旧正文；点击来源会按当前权限重新拉取详情复核状态。

import { Alert, Button, Descriptions, Empty, Space, Tag, Typography } from 'antd';
import { useState } from 'react';
import type { ContextPreview, ContextReceipt, ContextSource } from '../api/types';
import {
  availabilityLabel,
  availabilityReason,
  contextSourceLabel,
  executionLabel,
  receiptFacts,
  receiptStatusDisplay,
  scopeLabel,
} from '../lib/execution';
import { fmtBytes } from '../lib/format';

const AVAIL_COLOR: Record<string, string> = {
  available: 'green',
  changed: 'orange',
  missing: 'red',
  revoked: 'default',
  unknown: 'orange',
};

function availabilityColor(a?: string | null): string {
  return AVAIL_COLOR[a ?? ''] ?? 'default';
}

function serviceText(svc?: { origin: string; model: string } | null): string {
  return svc ? `${svc.origin}（${svc.model}）` : '未配置（仅本地关键词可用）';
}

function SourceRow({ source, clicked, onCheck }: { source: ContextSource; clicked: boolean; onCheck: () => void }) {
  return (
    <div style={{ fontSize: 12, wordBreak: 'break-word' }}>
      <Button
        type="link"
        size="small"
        onClick={onCheck}
        style={{ padding: 0, height: 'auto', whiteSpace: 'normal', textAlign: 'left' }}
      >
        {contextSourceLabel(source)}
      </Button>
      <Tag color={availabilityColor(source.availability)} style={{ marginLeft: 4 }}>
        {availabilityLabel(source.availability)}
      </Tag>
      {clicked && (
        <div style={{ color: '#8c8c8c' }}>
          已按当前权限复核：{availabilityReason(source.availability)}。只显示定位信息与当前状态，不回显来源正文。
        </div>
      )}
    </div>
  );
}

const roundKey = (receipts: ContextReceipt[], index: number) => `${receipts[index]?.round ?? 0}:${index}`;

export function ExecutionContext({
  context,
  receipts = [],
  onRecheck,
}: {
  context?: ContextPreview | null;
  receipts?: ContextReceipt[];
  /** 重新拉取任务详情，按当前权限复核来源状态。 */
  onRecheck?: () => void;
}) {
  const [checked, setChecked] = useState<{ index: number; sourceIndex: number } | null>(null);
  const atts = context?.attachments ?? [];
  const k = context?.knowledge;
  const hasAuth = atts.length > 0 || Boolean(k?.enabled);
  const checkedReceipt = checked ? receipts[checked.index] : undefined;
  const checkedSource = checked && checkedReceipt ? checkedReceipt.sources?.[checked.sourceIndex] : undefined;

  // 按轮分组（保持服务端按动作登记的顺序）。
  const rounds: { round: number; items: { receipt: ContextReceipt; index: number }[] }[] = [];
  receipts.forEach((receipt, index) => {
    const last = rounds[rounds.length - 1];
    if (last && last.round === receipt.round) {
      last.items.push({ receipt, index });
    } else {
      rounds.push({ round: receipt.round, items: [{ receipt, index }] });
    }
  });

  if (!hasAuth && receipts.length === 0) {
    return (
      <Empty
        image={Empty.PRESENTED_IMAGE_SIMPLE}
        description="这个任务没有资料授权，也没有资料工具回执"
        style={{ margin: '12px 0' }}
      />
    );
  }

  return (
    <Space direction="vertical" size={12} style={{ width: '100%' }}>
      <Descriptions
        size="small"
        bordered
        column={1}
        title="当前资料授权"
        items={[
          {
            key: 'atts',
            label: '附件',
            children: atts.length ? (
              <Space direction="vertical" size={2} style={{ fontSize: 12 }}>
                {atts.map((a) => (
                  <span key={a.id} style={{ wordBreak: 'break-word' }}>
                    #{a.id} {a.name}（{fmtBytes(a.size)}，版本{' '}
                    <Typography.Text className="mono" style={{ fontSize: 11 }} copyable={{ text: a.version }}>
                      {a.version.slice(0, 12)}…
                    </Typography.Text>
                    ）
                  </span>
                ))}
              </Space>
            ) : (
              '未授权附件'
            ),
          },
          {
            key: 'knowledge',
            label: '知识库检索',
            children: k?.enabled ? (
              <Space direction="vertical" size={2} style={{ fontSize: 12 }}>
                <span>已开启（范围：{(k.scopes ?? []).map(scopeLabel).join('、') || '本项目、全局'}）</span>
                <span>嵌入服务：{serviceText(k.embedding)}</span>
                <span>重排服务：{serviceText(k.rerank)}</span>
              </Space>
            ) : (
              '未开启'
            ),
          },
        ]}
      />

      {(checked || checkedReceipt) && (
        <Alert
          type={checkedSource?.availability === 'available' ? 'info' : 'warning'}
          showIcon
          message={
            checkedSource
              ? `当前权限复核：${availabilityLabel(checkedSource.availability)}`
              : '来源已不在当前回执里，请刷新详情后重新查看'
          }
          description={
            checkedSource
              ? `${availabilityReason(checkedSource.availability)}。只显示定位信息与当前状态，不回显旧正文。`
              : '没有可显示的正文。'
          }
          action={
            <Button size="small" onClick={() => setChecked(null)}>
              关闭
            </Button>
          }
        />
      )}

      <div>
        <Typography.Text strong>资料工具回执（{receipts.length}）</Typography.Text>
        {receipts.length === 0 ? (
          <Typography.Text type="secondary" style={{ display: 'block', fontSize: 12, marginTop: 4 }}>
            还没有资料回执：模型调用 context.attachment 或 context.search 后在这里按轮列出。
          </Typography.Text>
        ) : (
          <Space direction="vertical" size={10} style={{ width: '100%', marginTop: 6 }}>
            {rounds.map((group) => (
              <div key={group.round}>
                <Typography.Text strong style={{ fontSize: 13 }}>
                  第 {group.round} 轮（{group.items.length} 条）
                </Typography.Text>
                <Space direction="vertical" size={8} style={{ width: '100%', marginTop: 4 }}>
                  {group.items.map(({ receipt, index }) => {
                    const status = receiptStatusDisplay(receipt.status);
                    const facts = receiptFacts(receipt);
                    return (
                      <div
                        key={roundKey(receipts, index)}
                        className="context-receipt"
                        style={{ border: '1px solid #f0f0f0', borderRadius: 6, padding: '6px 10px' }}
                      >
                        <Space size={6} wrap>
                          <Tag color={status.color}>{status.label}</Tag>
                          <Typography.Text strong className="mono" style={{ fontSize: 12 }}>
                            {receipt.tool}
                          </Typography.Text>
                          {receipt.resultCode && <Tag>{executionLabel(receipt.resultCode)}</Tag>}
                          {facts.map((f) => (
                            <Tag key={f}>{f}</Tag>
                          ))}
                          <Typography.Text type="secondary" className="mono" style={{ fontSize: 11 }}>
                            运行 {receipt.runId || '—'}
                          </Typography.Text>
                        </Space>
                        <div style={{ fontSize: 12, wordBreak: 'break-word', marginTop: 4 }}>
                          {receipt.summary || '—'}
                        </div>
                        {!!receipt.sources?.length && (
                          <Space direction="vertical" size={4} style={{ width: '100%', marginTop: 4 }}>
                            {receipt.sources.map((src, sourceIndex) => (
                              <SourceRow
                                key={sourceIndex}
                                source={src}
                                clicked={checked?.index === index && checked?.sourceIndex === sourceIndex}
                                onCheck={() => {
                                  setChecked({ index, sourceIndex });
                                  onRecheck?.();
                                }}
                              />
                            ))}
                          </Space>
                        )}
                      </div>
                    );
                  })}
                </Space>
              </div>
            ))}
          </Space>
        )}
      </div>
    </Space>
  );
}
