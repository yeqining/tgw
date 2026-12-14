package store

import (
	"context"
	"testing"
	"time"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

// TestMigration006RAGVectorsUpgradesFromV03 验证从 005 升级到 006：
// 新增 rag_chunks、rag_vectors、rag_index_state 三张表并给 rag_documents 补齐 index_status/index_error；
// 旧文档与 FTS5 检索不受影响；CHECK 约束、部分唯一索引、槽位唯一约束与删除文档级联清理均生效。
func TestMigration006RAGVectorsUpgradesFromV03(t *testing.T) {
	dir := t.TempDir()
	key, err := crypto.LoadOrCreateMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := model.NewFake(time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC))
	s, err := Open(context.Background(), dir, clock, key)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	db := s.DB()
	// 还原到 005 状态：删掉 006 新增的表、列与迁移登记。
	for _, stmt := range []string{
		"DROP TABLE IF EXISTS rag_vectors",
		"DROP TABLE IF EXISTS rag_chunks",
		"DROP TABLE IF EXISTS rag_index_state",
		"ALTER TABLE rag_documents DROP COLUMN index_error",
		"ALTER TABLE rag_documents DROP COLUMN index_status",
		"DELETE FROM schema_migrations WHERE version = '006_rag_vectors'",
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("还原到 005 结构失败（%s）：%v", stmt, err)
		}
	}
	// 用 005 时的列清单插入一篇旧文档。
	oldDoc, err := s.AddRAGDocument(ctx, RAGInput{
		Title:    "旧版知识库文档",
		FileName: "legacy.md",
		RelPath:  "global/legacy.md",
		Content:  "这是一篇升级前写入的文档，包含关键词 迁移回滚指南。",
	})
	if err != nil {
		t.Fatalf("005 写入旧文档失败：%v", err)
	}
	s.Close()

	// 重新打开：触发迁移 006。
	s2, err := Open(context.Background(), dir, clock, key)
	if err != nil {
		t.Fatalf("升级 006 后重新打开失败：%v", err)
	}
	t.Cleanup(func() { s2.Close() })

	var applied int
	if err := s2.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations WHERE version = '006_rag_vectors'").Scan(&applied); err != nil || applied != 1 {
		t.Fatalf("迁移 006 应被登记：applied=%d err=%v", applied, err)
	}
	for _, tbl := range []string{"rag_chunks", "rag_vectors", "rag_index_state"} {
		if len(tableColumns(t, s2, tbl)) == 0 {
			t.Fatalf("升级后应存在表 %s", tbl)
		}
	}
	docCols := tableColumns(t, s2, "rag_documents")
	if !hasCol(docCols, "index_status") || !hasCol(docCols, "index_error") {
		t.Fatalf("rag_documents 应包含 index_status 与 index_error 列：%v", docCols)
	}

	// 旧文档保留且 FTS 检索仍正常，默认 index_status = pending。
	got, err := s2.GetRAGDocument(ctx, oldDoc.ID)
	if err != nil || got.Title != "旧版知识库文档" {
		t.Fatalf("升级后旧文档应保留：got=%+v err=%v", got, err)
	}
	var st, errMsg string
	if err := s2.DB().QueryRowContext(ctx, "SELECT index_status, index_error FROM rag_documents WHERE id = ?", oldDoc.ID).Scan(&st, &errMsg); err != nil || st != "pending" || errMsg != "" {
		t.Fatalf("旧文档默认索引状态应为 pending/空：st=%q errMsg=%q err=%v", st, errMsg, err)
	}
	hits, err := s2.SearchRAG(ctx, RAGQuery{Q: "迁移回滚指南"})
	if err != nil || len(hits) != 1 || hits[0].Doc.ID != oldDoc.ID {
		t.Fatalf("升级后 FTS 检索应零回归：hits=%+v err=%v", hits, err)
	}

	// rag_index_state 预置单行 id=1，禁止插入第二行。
	var stateCnt, parentSz, chunkSz, overlap, slotCnt int
	if err := s2.DB().QueryRowContext(ctx, "SELECT COUNT(*), parent_size, chunk_size, overlap, slot_count FROM rag_index_state WHERE id = 1").
		Scan(&stateCnt, &parentSz, &chunkSz, &overlap, &slotCnt); err != nil {
		t.Fatalf("读取 rag_index_state 失败：%v", err)
	}
	if stateCnt != 1 || parentSz != 2000 || chunkSz != 300 || overlap != 50 || slotCnt != 0 {
		t.Fatalf("rag_index_state 默认值不对：cnt=%d parent=%d chunk=%d overlap=%d slots=%d", stateCnt, parentSz, chunkSz, overlap, slotCnt)
	}
	if _, err := s2.DB().ExecContext(ctx, "INSERT INTO rag_index_state (id) VALUES (2)"); err == nil {
		t.Errorf("rag_index_state 应限制 id = 1")
	}

	// 验证 rag_chunks：两个父块各自带子块 seq=0（验证子块不会与同一文档内另一父块的 seq=0 冲突）。
	now := clock.Now()
	p0Res, err := s2.DB().ExecContext(ctx, `INSERT INTO rag_chunks (doc_id, kind, parent_id, seq, start_rune, end_rune, content, created_at)
		VALUES (?, 'parent', NULL, 0, 0, 10, '父块零', ?)`, oldDoc.ID, now)
	if err != nil {
		t.Fatalf("写入父块 0 失败：%v", err)
	}
	p0ID, _ := p0Res.LastInsertId()

	p1Res, err := s2.DB().ExecContext(ctx, `INSERT INTO rag_chunks (doc_id, kind, parent_id, seq, start_rune, end_rune, content, created_at)
		VALUES (?, 'parent', NULL, 1, 10, 20, '父块一', ?)`, oldDoc.ID, now)
	if err != nil {
		t.Fatalf("写入父块 1 失败：%v", err)
	}
	p1ID, _ := p1Res.LastInsertId()

	// 同文档重复父块 seq 应被唯一索引拒绝。
	if _, err := s2.DB().ExecContext(ctx, `INSERT INTO rag_chunks (doc_id, kind, parent_id, seq, start_rune, end_rune, content, created_at)
		VALUES (?, 'parent', NULL, 0, 0, 5, '重复父块', ?)`, oldDoc.ID, now); err == nil {
		t.Errorf("同一文档重复的父块 seq 应被拒绝")
	}
	// parent 带 parent_id 或 child 缺 parent_id 应被 CHECK 拒绝。
	if _, err := s2.DB().ExecContext(ctx, `INSERT INTO rag_chunks (doc_id, kind, parent_id, seq, start_rune, end_rune, content, created_at)
		VALUES (?, 'parent', ?, 2, 0, 5, '非法父块', ?)`, oldDoc.ID, p0ID, now); err == nil {
		t.Errorf("parent 块带 parent_id 应被 CHECK 拒绝")
	}
	if _, err := s2.DB().ExecContext(ctx, `INSERT INTO rag_chunks (doc_id, kind, parent_id, seq, start_rune, end_rune, content, created_at)
		VALUES (?, 'child', NULL, 0, 0, 5, '孤儿子块', ?)`, oldDoc.ID, now); err == nil {
		t.Errorf("child 块缺 parent_id 应被 CHECK 拒绝")
	}

	c0Res, err := s2.DB().ExecContext(ctx, `INSERT INTO rag_chunks (doc_id, kind, parent_id, seq, start_rune, end_rune, content, created_at)
		VALUES (?, 'child', ?, 0, 0, 5, '子块0-0', ?)`, oldDoc.ID, p0ID, now)
	if err != nil {
		t.Fatalf("写入父块 0 的子块 0 失败：%v", err)
	}
	c0ID, _ := c0Res.LastInsertId()

	c1Res, err := s2.DB().ExecContext(ctx, `INSERT INTO rag_chunks (doc_id, kind, parent_id, seq, start_rune, end_rune, content, created_at)
		VALUES (?, 'child', ?, 0, 10, 15, '子块1-0', ?)`, oldDoc.ID, p1ID, now)
	if err != nil {
		t.Fatalf("写入父块 1 的子块 0 失败（不同父块应允许各自从 seq=0 开始）：%v", err)
	}
	c1ID, _ := c1Res.LastInsertId()

	// 同父块重复子块 seq 应被唯一索引拒绝。
	if _, err := s2.DB().ExecContext(ctx, `INSERT INTO rag_chunks (doc_id, kind, parent_id, seq, start_rune, end_rune, content, created_at)
		VALUES (?, 'child', ?, 0, 5, 10, '重复子块', ?)`, oldDoc.ID, p0ID, now); err == nil {
		t.Errorf("同一父块重复的子块 seq 应被拒绝")
	}

	// 验证 rag_vectors 与槽位唯一约束。
	if _, err := s2.DB().ExecContext(ctx, `INSERT INTO rag_vectors (chunk_id, model, dim, slot, valid) VALUES (?, 'text-embedding-3-small', 4, 0, 1)`, c0ID); err != nil {
		t.Fatalf("写入向量槽位 0 失败：%v", err)
	}
	if _, err := s2.DB().ExecContext(ctx, `INSERT INTO rag_vectors (chunk_id, model, dim, slot, valid) VALUES (?, 'text-embedding-3-small', 4, 0, 1)`, c1ID); err == nil {
		t.Errorf("重复的 slot 应被 UNIQUE 约束拒绝")
	}
	if _, err := s2.DB().ExecContext(ctx, `INSERT INTO rag_vectors (chunk_id, model, dim, slot, valid) VALUES (?, 'text-embedding-3-small', 4, 1, 1)`, c1ID); err != nil {
		t.Fatalf("写入向量槽位 1 失败：%v", err)
	}

	// 验证删除文档时在 foreign_keys=1 下能顺利级联删除全部父块、子块与向量行。
	if err := s2.DeleteRAGDocument(ctx, oldDoc.ID); err != nil {
		t.Fatalf("删除带父子块与向量的文档失败：%v", err)
	}
	var chunkLeft, vecLeft int
	if err := s2.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM rag_chunks WHERE doc_id = ?", oldDoc.ID).Scan(&chunkLeft); err != nil {
		t.Fatal(err)
	}
	if err := s2.DB().QueryRowContext(ctx, "SELECT COUNT(*) FROM rag_vectors").Scan(&vecLeft); err != nil {
		t.Fatal(err)
	}
	if chunkLeft != 0 || vecLeft != 0 {
		t.Fatalf("删除文档后父子块与向量应全部级联清空：chunks=%d vectors=%d", chunkLeft, vecLeft)
	}
}
