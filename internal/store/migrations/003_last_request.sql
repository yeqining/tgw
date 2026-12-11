-- 003: 上游的「最近请求结果」（规格 FR-062）。
-- 原先只有 last_probe_at / last_probe_ok，只记录主动探测；真实流量把上游打下架时看板仍显示更早的探测结果。
-- 改为 last_request_*：真实调用与主动探测都更新。旧列保留不删，升级前的探测记录回填到新列，
-- 看板不会因为升级而丢掉已有的信息。
-- 回填的 outcome：探测成功是 success，失败按 failure 记（旧列没有区分配额耗尽、凭据失效等类别）。

ALTER TABLE upstream_runtime ADD COLUMN last_request_at INTEGER;
ALTER TABLE upstream_runtime ADD COLUMN last_request_ok INTEGER;
ALTER TABLE upstream_runtime ADD COLUMN last_request_outcome TEXT;

UPDATE upstream_runtime
SET last_request_at = last_probe_at,
    last_request_ok = last_probe_ok,
    last_request_outcome = CASE WHEN last_probe_ok = 1 THEN 'success' ELSE 'failure' END
WHERE last_probe_at IS NOT NULL;
