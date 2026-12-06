// 把筛选条件放在地址栏里：可以收藏、分享，其他页面也能带着条件链接过来（例如 /calls?keyId=3）。

import { useCallback } from 'react';
import { useSearchParams } from 'react-router-dom';

export interface UrlState {
  params: URLSearchParams;
  /**
   * 用一组条件替换地址栏：值为 undefined 或空串的键表示「不筛选」。
   * 没有出现在 conditions 里的旧条件会被清除，地址栏始终与界面上的筛选一致。
   */
  write: (conditions: Record<string, string | undefined>) => void;
  /** 清除全部条件。 */
  clear: () => void;
}

export function useUrlState(): UrlState {
  const [params, setParams] = useSearchParams();

  const write = useCallback(
    (conditions: Record<string, string | undefined>) => {
      const next = new URLSearchParams();
      for (const [key, value] of Object.entries(conditions)) {
        if (value !== undefined && value !== '') next.set(key, value);
      }
      // 用替换而不是新增历史记录：每改一次筛选就多一条历史，回退按钮会变得很难用。
      setParams(next, { replace: true });
    },
    [setParams],
  );

  const clear = useCallback(() => setParams({}, { replace: true }), [setParams]);

  return { params, write, clear };
}
