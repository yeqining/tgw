// 写操作的统一封装：执行期间给出忙碌状态，失败时把后端的错误信息提示给使用者。

import { useCallback, useState } from 'react';
import { App } from 'antd';
import { errorMessage } from '../api/client';

export function useAction() {
  const { message } = App.useApp();
  const [busy, setBusy] = useState(false);

  /** 执行 fn；成功时可选地提示 success，失败时提示错误。返回是否成功。 */
  const run = useCallback(
    async (fn: () => Promise<unknown>, success?: string): Promise<boolean> => {
      setBusy(true);
      try {
        await fn();
        if (success) message.success(success);
        return true;
      } catch (err) {
        message.error(errorMessage(err));
        return false;
      } finally {
        setBusy(false);
      }
    },
    [message],
  );

  return { busy, run };
}
