// 删除前的确认：先查询受影响的对象并列出来，确认后才真正删除（规格 User Story 4 场景 8）。

import { Modal, Typography, App } from 'antd';
import type { ReactNode } from 'react';
import { errorMessage } from '../api/client';
import type { DeleteImpact } from '../api/types';

export interface DeleteOptions {
  title: string;
  /** 对象的名称或说明。 */
  what: ReactNode;
  /** 查询受影响的对象；返回 null 表示不需要确认，直接删除。 */
  impact: () => Promise<DeleteImpact | null>;
  onConfirm: () => Promise<unknown>;
  /** 删除成功后的回调，例如刷新列表。 */
  onDone?: () => void;
}

export function useConfirmDelete() {
  const { message } = App.useApp();
  const [modal, contextHolder] = Modal.useModal();

  return {
    contextHolder,
    confirmDelete: async (opts: DeleteOptions): Promise<void> => {
      let impact: DeleteImpact | null = null;
      try {
        impact = await opts.impact();
      } catch (err) {
        message.error(errorMessage(err));
        return;
      }
      const referenced = impact !== null && (impact.groups.length > 0 || impact.keys.length > 0);
      modal.confirm({
        title: opts.title,
        okText: referenced ? '仍然删除' : '删除',
        okButtonProps: { danger: true },
        cancelText: '取消',
        content: (
          <div>
            <Typography.Paragraph style={{ marginBottom: 8 }}>
              将删除 {opts.what}。{referenced ? ' 它仍然被下面的对象使用，删除后这些对象会失去对它的访问：' : ''}
            </Typography.Paragraph>
            {impact && impact.groups.length > 0 && (
              <Typography.Paragraph style={{ marginBottom: 4 }}>
                Token组：{impact.groups.map((g) => g.modelName).join('、')}
              </Typography.Paragraph>
            )}
            {impact && impact.keys.length > 0 && (
              <Typography.Paragraph style={{ marginBottom: 0 }}>
                对外 Key：{impact.keys.map((k) => `${k.name}（${k.keyHint}）`).join('、')}
              </Typography.Paragraph>
            )}
          </div>
        ),
        onOk: async () => {
          try {
            await opts.onConfirm();
            message.success('已删除');
            opts.onDone?.();
          } catch (err) {
            message.error(errorMessage(err));
          }
        },
      });
    },
  };
}
