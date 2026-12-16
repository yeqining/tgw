import { Alert, Button, Segmented, Select, Space, Typography } from 'antd';
import { useMemo, useState } from 'react';
import { fmtElapsed } from '../lib/format';
import { parseTaskOutput, type OutputEntry } from '../lib/taskOutput';
import './taskOutput.css';

const labels = {
  result: '执行结果',
  error: '错误信息',
  message: '助手消息',
  tool: '工具',
  log: '日志',
  other: '其他输出',
};
const tailOptions = [200, 500, 2000].map((value) => ({ value, label: `最近 ${value} 行` }));

function OutputRow({ entry }: { entry: OutputEntry }) {
  const { kind, text, status, duration, turns } = entry;
  const label = [
    labels[kind],
    status && `HTTP ${status}`,
    duration != null && fmtElapsed(duration),
    turns != null && `${turns} 轮`,
  ]
    .filter(Boolean)
    .join(' · ');
  const body = <div className="output-body">{text}</div>;
  if (kind === 'error') return <Alert type="error" showIcon message={label} description={body} />;
  if (kind === 'other' || (kind === 'tool' && text.length > 180)) {
    return (
      <details className="output-entry">
        <summary>
          {label} · {text.slice(0, 80)}
          {text.length > 80 ? '…' : ''}
        </summary>
        {body}
      </details>
    );
  }
  return (
    <div className="output-entry" data-kind={kind}>
      <strong>{label}</strong>
      {body}
    </div>
  );
}

interface Props {
  raw: string;
  tailLines: number;
  onTailLinesChange: (value: number) => void;
  onRefresh: () => void;
}

export function TaskOutput({ raw, tailLines, onTailLinesChange, onRefresh }: Props) {
  const [mode, setMode] = useState('可读输出');
  const { latest, entries } = useMemo(() => parseTaskOutput(raw || ''), [raw]);
  return (
    <section className="task-output" aria-label="最近一次执行的输出">
      <div className="output-toolbar">
        <Typography.Text strong>最近一次执行的输出</Typography.Text>
        <Space size={8} wrap>
          <Segmented size="small" options={['可读输出', '原始输出']} value={mode} onChange={setMode} />
          <Select<number>
            size="small"
            aria-label="输出行数"
            value={tailLines}
            options={tailOptions}
            onChange={onTailLinesChange}
            style={{ width: 128 }}
          />
          <Button size="small" onClick={onRefresh}>
            刷新输出
          </Button>
        </Space>
      </div>
      {!raw?.trim() ? (
        <Typography.Text type="secondary">（暂无输出）</Typography.Text>
      ) : mode === '原始输出' ? (
        <pre className="mono output-raw">{raw}</pre>
      ) : latest ? (
        <>
          <OutputRow entry={latest} />
          {entries.length > 0 && (
            <details className="output-history" open={entries.length <= 3}>
              <summary>执行过程（{entries.length}）</summary>
              <div className="output-list">
                {entries.map((entry, i) => (
                  <OutputRow key={i} entry={entry} />
                ))}
              </div>
            </details>
          )}
        </>
      ) : (
        <Typography.Text type="secondary">暂未收到正文，可切换到原始输出查看事件。</Typography.Text>
      )}
    </section>
  );
}
