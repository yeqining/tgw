-- 旧组保留上游级粘滞。创建新组时应用显式写入会话策略。
ALTER TABLE token_groups ADD COLUMN routing_strategy TEXT NOT NULL DEFAULT 'legacy'
 CHECK (routing_strategy IN ('legacy','random','session','cache','primary'));
ALTER TABLE calls ADD COLUMN cache_read_tokens INTEGER;
ALTER TABLE calls ADD COLUMN cache_write_tokens INTEGER;
ALTER TABLE calls ADD COLUMN routing_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE call_attempts ADD COLUMN cache_read_tokens INTEGER;
ALTER TABLE call_attempts ADD COLUMN cache_write_tokens INTEGER;
ALTER TABLE call_attempts ADD COLUMN routing_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE calls ADD COLUMN session_source TEXT NOT NULL DEFAULT '';
ALTER TABLE calls ADD COLUMN session_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE calls ADD COLUMN switch_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE calls ADD COLUMN routing_strategy TEXT NOT NULL DEFAULT '';
ALTER TABLE calls ADD COLUMN affinity_hit INTEGER NOT NULL DEFAULT 0;
ALTER TABLE calls ADD COLUMN affinity_changed INTEGER NOT NULL DEFAULT 0;
