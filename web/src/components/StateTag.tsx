import { Tag } from 'antd';
import type { EffectiveState } from '../api/types';
import { REASON_LABEL } from '../lib/labels';

interface Props {
  state: EffectiveState;
  /** 自动下架的原因；在架与部分可用时忽略。 */
  reason?: string | null;
  /** 是否处于恢复期（份额降低）。 */
  inRecovery?: boolean;
}

/**
 * 上游的服务状态标签：在架（绿色）、部分可用（橙色，部分模型不可用、其余照常承接调用）、
 * 下架（红色，带原因）、人工下架（灰色）。
 */
export function StateTag({ state, reason, inRecovery }: Props) {
  if (state === 'serving') {
    return <Tag color="green">{inRecovery ? '在架 · 恢复期' : '在架'}</Tag>;
  }
  if (state === 'partial') {
    return <Tag color="orange">部分可用</Tag>;
  }
  if (state === 'pinned_off') {
    return <Tag>人工下架</Tag>;
  }
  const label = reason ? (REASON_LABEL[reason] ?? reason) : '';
  return <Tag color="red">{label ? `下架 · ${label}` : '下架'}</Tag>;
}
