// 系统配置菜单与 .tmp 缓存清理接口（v0.3）。
// 由 index.ts 并入 api 对象，页面只通过 api 访问后端。

import { apiGet, apiPost, apiPut } from './client';
import type { CleanCacheInput, CleanCacheResult, PutStorageInput, SystemStorageView } from './types';

export const systemCalls = {
  getSystemStorage: () => apiGet<SystemStorageView>('/system/storage'),
  putSystemStorage: (input: PutStorageInput) => apiPut<SystemStorageView>('/system/storage', input),
  cleanSystemCache: (input: CleanCacheInput) => apiPost<CleanCacheResult>('/system/cache/clean', input),
};
