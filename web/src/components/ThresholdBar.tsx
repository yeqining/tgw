// 阈值用量的进度条：已用 / 上限，达到上限或接近上限时变色。
// 数量的含义随阈值的计量单位：requests 是次数，tokens 是 token 量（FR-061）。

import { Progress, Tag, Tooltip } from 'antd';
import type { Threshold } from '../api/types';
import { fmtNumber, fmtTime, fmtTokens } from '../lib/format';

export function ThresholdBar({ threshold }: { threshold: Threshold }) {
  const used = threshold.usage.used;
  const limit = threshold.limitCount;
  const unitLabel = threshold.unit === 'tokens' ? 'Token' : '次';
  const format = threshold.unit === 'tokens' ? fmtTokens : fmtNumber;
  const percent = limit > 0 ? Math.min(100, (used / limit) * 100) : 100;
  const status = used >= limit ? 'exception' : percent >= 80 ? 'normal' : 'success';
  return (
    <Tooltip
      trigger={['hover', 'focus']}
      title={`${threshold.name}：已用 ${fmtNumber(used)} / ${fmtNumber(limit)} ${unitLabel}，下次重置 ${fmtTime(threshold.usage.resetAt)}`}
    >
      {/* 数字放在进度条外面：挤在进度条里会被截断。 */}
      <div
        tabIndex={threshold.unit === 'tokens' ? 0 : undefined}
        style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 190 }}
      >
        <Progress
          percent={percent}
          status={status}
          size="small"
          showInfo={false}
          style={{ flex: 1, margin: 0, minWidth: 60 }}
        />
        <span style={{ fontSize: 12, whiteSpace: 'nowrap' }}>
          {format(used)} / {format(limit)} {unitLabel}
          {threshold.mode === 'observe' && (
            <Tag style={{ marginLeft: 4, marginRight: 0, lineHeight: '16px', fontSize: 11 }}>仅观察</Tag>
          )}
        </span>
      </div>
    </Tooltip>
  );
}
