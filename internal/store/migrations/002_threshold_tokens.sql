-- 002: 流量（token）阈值（规格 FR-061）。
-- thresholds.unit 扩展出 'tokens'：上限与已用量按窗口内的 token 总量计。
-- token 用量在响应完成后才能确定，因此记账写入扣减行与窗口行时需要 tokens 列；
-- 已有行按 requests 计量，tokens 恒为 0，不影响历史数据。

ALTER TABLE threshold_windows ADD COLUMN tokens INTEGER NOT NULL DEFAULT 0;

ALTER TABLE call_threshold_charges ADD COLUMN tokens INTEGER NOT NULL DEFAULT 0;
