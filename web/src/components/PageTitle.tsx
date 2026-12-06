import { Space, Typography } from 'antd';
import type { ReactNode } from 'react';

interface Props {
  title: string;
  /** 标题下方的一句说明。 */
  hint?: ReactNode;
  /** 右侧的操作按钮。 */
  extra?: ReactNode;
}

export function PageTitle({ title, hint, extra }: Props) {
  return (
    <div
      style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', gap: 16, marginBottom: 16 }}
    >
      <div>
        <Typography.Title level={4} style={{ marginTop: 0, marginBottom: hint ? 4 : 0 }}>
          {title}
        </Typography.Title>
        {hint && <Typography.Text type="secondary">{hint}</Typography.Text>}
      </div>
      {extra && <Space wrap>{extra}</Space>}
    </div>
  );
}
