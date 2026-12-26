import { Tooltip } from 'antd';
import { fmtNumber, fmtTokens } from '../lib/format';

type Count = number | null | undefined;

/** 只有缩写需要提示。成对显示时一次聚焦就能核对输入和输出。 */
function TokenText({ text, exact }: { text: string; exact?: string }) {
  if (!exact) return text;
  return (
    <Tooltip title={exact} trigger={['hover', 'focus']}>
      <span className="token-value" tabIndex={0}>
        {text}
      </span>
    </Tooltip>
  );
}

export function TokenCount({ value }: { value: Count }) {
  return (
    <TokenText
      text={fmtTokens(value)}
      exact={value != null && value >= 1000 ? `${fmtNumber(value)} Token` : undefined}
    />
  );
}

export function TokenPair({ usage }: { usage: { inputTokens: Count; outputTokens: Count } }) {
  const { inputTokens: input, outputTokens: output } = usage;
  const compact = (input ?? 0) >= 1000 || (output ?? 0) >= 1000;
  return (
    <TokenText
      text={`${fmtTokens(input)} / ${fmtTokens(output)}`}
      exact={compact ? `输入 ${fmtNumber(input)} / 输出 ${fmtNumber(output)} Token` : undefined}
    />
  );
}

export function CacheCount({ value }: { value: Count }) {
  return value == null ? <span className="cache-unreported">未上报</span> : <TokenCount value={value} />;
}

/** 未命中只在已上报读取量的样本内计算。写入量由上游独立报告。 */
export function CacheMiss({ input, read }: { input: Count; read: Count }) {
  if (read == null) return <CacheCount value={null} />;
  if (input == null || input < read) return '—';
  return <TokenCount value={input - read} />;
}
