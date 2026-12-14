-- 006_rag_vectors.sql：知识库父子分块与向量检索元数据（specs/003-project-workspace/data-model.md 2.5.1 节）。
-- 向量本体存放在 .tgw/rag/vectors.bin（连续小端 float32），本迁移只保存可事务化维护的元数据与槽位映射。

-- 父子分块（存小查大）：父块原样存储，子块用于嵌入与重排。
CREATE TABLE rag_chunks (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  doc_id      INTEGER NOT NULL REFERENCES rag_documents(id) ON DELETE CASCADE,
  kind        TEXT NOT NULL CHECK (kind IN ('parent', 'child')),
  parent_id   INTEGER REFERENCES rag_chunks(id) ON DELETE CASCADE,
  seq         INTEGER NOT NULL CHECK (seq >= 0),
  start_rune  INTEGER NOT NULL CHECK (start_rune >= 0),
  end_rune    INTEGER NOT NULL CHECK (end_rune >= start_rune),
  content     TEXT NOT NULL,
  created_at  INTEGER NOT NULL,
  CHECK ((kind = 'parent' AND parent_id IS NULL) OR (kind = 'child' AND parent_id IS NOT NULL))
);
CREATE UNIQUE INDEX idx_rag_chunks_parent_seq ON rag_chunks (doc_id, seq) WHERE kind = 'parent';
CREATE UNIQUE INDEX idx_rag_chunks_child_seq  ON rag_chunks (parent_id, seq) WHERE kind = 'child';
CREATE INDEX idx_rag_chunks_doc_kind          ON rag_chunks (doc_id, kind);

-- 子块向量槽位映射：只有子块有向量行；slot 是 vectors.bin 中连续向量的下标（从 0 起）。
CREATE TABLE rag_vectors (
  chunk_id  INTEGER PRIMARY KEY REFERENCES rag_chunks(id) ON DELETE CASCADE,
  model     TEXT NOT NULL,
  dim       INTEGER NOT NULL CHECK (dim > 0),
  slot      INTEGER NOT NULL UNIQUE CHECK (slot >= 0),
  valid     INTEGER NOT NULL DEFAULT 1 CHECK (valid IN (0, 1))
);
CREATE INDEX idx_rag_vectors_valid_slot ON rag_vectors (valid, slot);

-- 全局向量索引状态（单行表，id 恒为 1）。slot_count 决定 vectors.bin 的期望字节数（slot_count * dim * 4）。
CREATE TABLE rag_index_state (
  id           INTEGER PRIMARY KEY CHECK (id = 1),
  model        TEXT,
  dim          INTEGER NOT NULL DEFAULT 0 CHECK (dim >= 0),
  parent_size  INTEGER NOT NULL DEFAULT 2000 CHECK (parent_size > 0),
  chunk_size   INTEGER NOT NULL DEFAULT 300 CHECK (chunk_size > 0),
  overlap      INTEGER NOT NULL DEFAULT 50 CHECK (overlap >= 0),
  slot_count   INTEGER NOT NULL DEFAULT 0 CHECK (slot_count >= 0),
  built_at     INTEGER NOT NULL DEFAULT 0
);
INSERT INTO rag_index_state (id, model, dim, parent_size, chunk_size, overlap, slot_count, built_at)
VALUES (1, NULL, 0, 2000, 300, 50, 0, 0);

-- 文档级语义索引状态与最近一次失败原因（FR-242、contracts/dashboard-api.md 6.1）。
ALTER TABLE rag_documents ADD COLUMN index_status TEXT NOT NULL DEFAULT 'pending' CHECK (index_status IN ('pending', 'indexed', 'failed'));
ALTER TABLE rag_documents ADD COLUMN index_error  TEXT NOT NULL DEFAULT '';
