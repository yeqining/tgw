import { SearchOutlined } from '@ant-design/icons';
import { Button, Empty, Input } from 'antd';
import { useState } from 'react';
import type { ReactNode } from 'react';

/** 仅用于已取回完整列表的页面，查询文本不写入 URL。 */
export function useCollection<T>(items: T[], placeholder: string, fields: (item: T) => string[], extra?: ReactNode) {
  const [query, setQuery] = useState('');
  const term = query.trim().toLowerCase();
  const matches = term
    ? items.filter((item) => fields(item).some((value) => value?.toLowerCase().includes(term)))
    : items;
  const empty = term ? (
    <Empty description="没有匹配的内容" image={Empty.PRESENTED_IMAGE_SIMPLE}>
      <Button onClick={() => setQuery('')}>清除搜索</Button>
    </Empty>
  ) : null;
  const tools =
    items.length || query ? (
      <div className="collection-tools">
        <Input
          prefix={<SearchOutlined aria-hidden />}
          allowClear
          value={query}
          placeholder={placeholder}
          aria-label={placeholder}
          onChange={(event) => setQuery(event.target.value)}
        />
        {extra}
        <span className="collection-total" role="status">
          {term ? '匹配 ' + matches.length + ' / ' + items.length : '共 ' + items.length + ' 项'}
        </span>
      </div>
    ) : null;
  return { matches, empty, tools };
}
