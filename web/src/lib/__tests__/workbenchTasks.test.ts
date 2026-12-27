import { describe, expect, it } from 'vitest';
import {
  isWorkbenchTaskActive,
  workbenchTaskStateColor,
  workbenchTaskStateLabel,
  workbenchTaskUrl,
} from '../workbenchTasks';

describe('工作台任务展示辅助（T756）', () => {
  it('已知状态给出中文名与颜色，未知状态原样返回', () => {
    expect(workbenchTaskStateLabel('waiting_review')).toBe('待验收');
    expect(workbenchTaskStateLabel('running')).toBe('执行中');
    expect(workbenchTaskStateLabel('mystery')).toBe('mystery');
    expect(workbenchTaskStateColor('failed')).toBe('red');
    expect(workbenchTaskStateColor('mystery')).toBe('default');
  });

  it('终态（完成、失败、取消）不算进行中，其余状态都算', () => {
    for (const done of ['done', 'failed', 'cancelled']) expect(isWorkbenchTaskActive(done)).toBe(false);
    for (const live of ['queued', 'running', 'waiting_review', 'waiting_dep', 'waiting_pending', 'paused']) {
      expect(isWorkbenchTaskActive(live)).toBe(true);
    }
  });

  it('任务深链指向工作台任务面板并对任务号做编码', () => {
    expect(workbenchTaskUrl('ow-0b1c52587136')).toBe('/workbench/#/task/ow-0b1c52587136');
    expect(workbenchTaskUrl('ow-a/b')).toBe('/workbench/#/task/ow-a%2Fb');
  });
});
