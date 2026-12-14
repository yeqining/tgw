package store

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"tgw/internal/model"
	"tgw/internal/ragvec"
)

// 本文件负责知识库父子分块、向量槽位映射、索引状态与自愈压缩的数据库存取（T232、data-model.md 2.5.1 节）。

// RAGChunkHitDetail 把命中的子块与其所属父块、文档元信息打包在一起，供混合检索与重排使用。
type RAGChunkHitDetail struct {
	Doc    *model.RAGDocument
	Child  *model.RAGChunk
	Parent *model.RAGChunk
}

// RAGDocStats 汇总文档级语义索引统计（用于 GET /api/rag/index-state）。
type RAGDocStats struct {
	Documents   int
	Indexed     int
	Failed      int
	Pending     int
	ValidChunks int
}

// GetRAGIndexState 读取全局向量索引状态（rag_index_state 单行表）。
func (s *Store) GetRAGIndexState(ctx context.Context) (model.RAGIndexState, error) {
	var st model.RAGIndexState
	var m sql.NullString
	err := s.db.QueryRowContext(ctx,
		"SELECT model, dim, parent_size, chunk_size, overlap, slot_count, built_at FROM rag_index_state WHERE id = 1").
		Scan(&m, &st.Dim, &st.ParentSize, &st.ChunkSize, &st.Overlap, &st.SlotCount, &st.BuiltAt)
	if err != nil {
		return st, mapErr(err)
	}
	if m.Valid {
		st.Model = m.String
	}
	return st, nil
}

// GetRAGDocStats 返回当前所有知识库文档的索引状态计数与有效子块向量总数。
func (s *Store) GetRAGDocStats(ctx context.Context) (RAGDocStats, error) {
	var st RAGDocStats
	rows, err := s.db.QueryContext(ctx, "SELECT index_status, COUNT(*) FROM rag_documents GROUP BY index_status")
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return st, err
		}
		st.Documents += n
		switch model.RAGIndexStatus(status) {
		case model.RAGIndexIndexed:
			st.Indexed += n
		case model.RAGIndexFailed:
			st.Failed += n
		default:
			st.Pending += n
		}
	}
	if err := rows.Err(); err != nil {
		return st, err
	}
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM rag_vectors WHERE valid = 1").Scan(&st.ValidChunks); err != nil {
		return st, err
	}
	return st, nil
}

// CheckRAGVectorConsistency 核对 rag_vectors 与 rag_index_state 元数据是否自洽：
// 所有 valid = 1 的行必须使用相同模型名与维度、与 rag_index_state 一致，且 slot < slot_count。
func (s *Store) CheckRAGVectorConsistency(ctx context.Context) (consistent bool, err error) {
	st, err := s.GetRAGIndexState(ctx)
	if err != nil {
		return false, err
	}
	var bad int
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM rag_vectors
		WHERE valid = 1 AND (model != ? OR dim != ? OR slot < 0 OR slot >= ?)`,
		st.Model, st.Dim, st.SlotCount).Scan(&bad)
	if err != nil {
		return false, err
	}
	if bad > 0 {
		return false, nil
	}
	return true, nil
}

// PlanRAGSlots 为 count 个新子块向量规划可写槽位：
// 优先复用 [0, slot_count) 中当前未被 valid=1 占用的空闲槽位，不足时从 slot_count 起顺延追加。
// 注意：覆盖更新已有文档时不复用该文档自己的现役槽位，确保事务提交前若写盘/嵌入失败不会损毁旧向量。
func (s *Store) PlanRAGSlots(ctx context.Context, count int) (assigned []int, newSlotCount int, err error) {
	st, err := s.GetRAGIndexState(ctx)
	if err != nil {
		return nil, 0, err
	}
	if count <= 0 {
		return nil, st.SlotCount, nil
	}
	occupied := make(map[int]bool, st.SlotCount)
	rows, err := s.db.QueryContext(ctx, "SELECT slot FROM rag_vectors WHERE valid = 1")
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var slot int
		if err := rows.Scan(&slot); err != nil {
			return nil, 0, err
		}
		occupied[slot] = true
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var reusable []int
	for i := 0; i < st.SlotCount; i++ {
		if !occupied[i] {
			reusable = append(reusable, i)
		}
	}
	assigned, newSlotCount = ragvec.AllocateSlots(reusable, st.SlotCount, count)
	return assigned, newSlotCount, nil
}

// AddRAGDocumentWithIndex 在单个事务内写入新文档、父子分块、子块向量槽位并更新索引状态（FR-242 原子性）。
func (s *Store) AddRAGDocumentWithIndex(ctx context.Context, in RAGInput, parents []ragvec.ParentChunk,
	modelName string, dim int, slots []int, newSlotCount int) (*model.RAGDocument, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = strings.TrimSpace(in.FileName)
	}
	if title == "" {
		return nil, model.Invalid("文档标题不能为空")
	}
	childTotal := countChildren(parents)
	if childTotal != len(slots) {
		return nil, fmt.Errorf("子块数量（%d）与槽位数量（%d）不符", childTotal, len(slots))
	}

	now := s.Now()
	d := &model.RAGDocument{
		ProjectID:   in.ProjectID,
		Title:       title,
		FileName:    strings.TrimSpace(in.FileName),
		RelPath:     in.RelPath,
		Content:     in.Content,
		SizeBytes:   int64(len(in.Content)),
		IndexStatus: model.RAGIndexIndexed,
		ChunkCount:  childTotal,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	err := s.InTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO rag_documents
			(project_id, title, file_name, rel_path, content, size_bytes, index_status, index_error, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, 'indexed', '', ?, ?)`,
			nullInt64(d.ProjectID), d.Title, d.FileName, d.RelPath, d.Content, d.SizeBytes, d.CreatedAt, d.UpdatedAt)
		if err != nil {
			return mapErr(err)
		}
		d.ID, _ = res.LastInsertId()
		if err := writeDocChunksAndVectorsTx(ctx, tx, d.ID, parents, modelName, dim, slots, newSlotCount, now); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return d, nil
}

// UpdateRAGDocumentWithIndex 在单个事务内更新文档正文、替换父子分块与向量槽位并更新索引状态。
// 返回旧文档释放的槽位号列表（调用方应随后对向量文件原地清零）。
func (s *Store) UpdateRAGDocumentWithIndex(ctx context.Context, d *model.RAGDocument, parents []ragvec.ParentChunk,
	modelName string, dim int, slots []int, newSlotCount int) (freedSlots []int, err error) {
	if strings.TrimSpace(d.Title) == "" {
		return nil, model.Invalid("文档标题不能为空")
	}
	childTotal := countChildren(parents)
	if childTotal != len(slots) {
		return nil, fmt.Errorf("子块数量（%d）与槽位数量（%d）不符", childTotal, len(slots))
	}
	d.SizeBytes = int64(len(d.Content))
	d.UpdatedAt = s.Now()
	d.IndexStatus = model.RAGIndexIndexed
	d.IndexError = ""
	d.ChunkCount = childTotal

	err = s.InTx(ctx, func(tx *sql.Tx) error {
		old, err := docVectorSlotsTx(ctx, tx, d.ID)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE rag_documents
			SET title = ?, content = ?, size_bytes = ?, index_status = 'indexed', index_error = '', updated_at = ?
			WHERE id = ?`,
			d.Title, d.Content, d.SizeBytes, d.UpdatedAt, d.ID)
		if err != nil {
			return mapErr(err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM rag_chunks WHERE doc_id = ?", d.ID); err != nil {
			return err
		}
		if err := writeDocChunksAndVectorsTx(ctx, tx, d.ID, parents, modelName, dim, slots, newSlotCount, d.UpdatedAt); err != nil {
			return err
		}
		freedSlots = excludeSlots(old, slots)
		return nil
	})
	return freedSlots, err
}

// ReplaceDocIndex 为一篇既有文档替换父子分块与向量映射（用于 POST /api/rag/reindex 或向量文件自愈重建）。
// 返回被替换后不再使用的旧槽位列表。
func (s *Store) ReplaceDocIndex(ctx context.Context, docID int64, parents []ragvec.ParentChunk,
	modelName string, dim int, slots []int, newSlotCount int) (freedSlots []int, err error) {
	childTotal := countChildren(parents)
	if childTotal != len(slots) {
		return nil, fmt.Errorf("子块数量（%d）与槽位数量（%d）不符", childTotal, len(slots))
	}
	now := s.Now()
	err = s.InTx(ctx, func(tx *sql.Tx) error {
		old, err := docVectorSlotsTx(ctx, tx, docID)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx,
			"UPDATE rag_documents SET index_status = 'indexed', index_error = '' WHERE id = ?", docID)
		if err != nil {
			return mapErr(err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM rag_chunks WHERE doc_id = ?", docID); err != nil {
			return err
		}
		if err := writeDocChunksAndVectorsTx(ctx, tx, docID, parents, modelName, dim, slots, newSlotCount, now); err != nil {
			return err
		}
		freedSlots = excludeSlots(old, slots)
		return nil
	})
	return freedSlots, err
}

// MarkRAGDocIndexFailed 记录某篇文档索引失败并清空其残余分块与向量（FR-242：失败不留残缺记录）。
// 返回被释放的旧槽位供清零。
func (s *Store) MarkRAGDocIndexFailed(ctx context.Context, docID int64, errMsg string) (freedSlots []int, err error) {
	err = s.InTx(ctx, func(tx *sql.Tx) error {
		old, err := docVectorSlotsTx(ctx, tx, docID)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx,
			"UPDATE rag_documents SET index_status = 'failed', index_error = ? WHERE id = ?",
			strings.TrimSpace(errMsg), docID)
		if err != nil {
			return mapErr(err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM rag_chunks WHERE doc_id = ?", docID); err != nil {
			return err
		}
		freedSlots = old
		return nil
	})
	return freedSlots, err
}

// ProjectRAGVectorSlots 返回指定项目下所有文档占用的有效向量槽位与维度（删除项目前用于清零向量文件）。
func (s *Store) ProjectRAGVectorSlots(ctx context.Context, projectID int64) (slots []int, dim int, err error) {
	if err := s.db.QueryRowContext(ctx, "SELECT dim FROM rag_index_state WHERE id = 1").Scan(&dim); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT v.slot FROM rag_vectors v
		JOIN rag_chunks c ON c.id = v.chunk_id
		JOIN rag_documents d ON d.id = c.doc_id
		WHERE d.project_id = ? AND v.valid = 1`, projectID)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var slot int
		if err := rows.Scan(&slot); err != nil {
			return nil, 0, err
		}
		slots = append(slots, slot)
	}
	return slots, dim, rows.Err()
}

// DeleteRAGDocumentWithSlots 删除文档并同步级联删除其分块与向量，返回需要原地清零的槽位与向量维度。
func (s *Store) DeleteRAGDocumentWithSlots(ctx context.Context, id int64) (freedSlots []int, dim int, err error) {
	err = s.InTx(ctx, func(tx *sql.Tx) error {
		old, err := docVectorSlotsTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, "SELECT dim FROM rag_index_state WHERE id = 1").Scan(&dim); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, "DELETE FROM rag_documents WHERE id = ?", id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		freedSlots = old
		return nil
	})
	return freedSlots, dim, err
}

// InvalidateAllRAGVectors 作废全部现有向量（清空 rag_vectors、重置索引状态、文档全部标回 pending，保留 rag_chunks）。
func (s *Store) InvalidateAllRAGVectors(ctx context.Context, newModel string) (bool, error) {
	var invalidated bool
	err := s.InTx(ctx, func(tx *sql.Tx) error {
		inv, err := invalidateRAGVectorsTx(ctx, tx, newModel)
		if err != nil {
			return err
		}
		invalidated = inv
		return nil
	})
	return invalidated, err
}

// ListValidRAGVectorSlots 按作用域列出当前所有有效子块向量槽位及「槽位 → 子块 ID」映射。
// 作用域规则与 SearchRAG 一致：projectID 为 nil 仅全局库；非 nil 时默认本项目 + 全局库，excludeGlobal 为真时仅本项目。
func (s *Store) ListValidRAGVectorSlots(ctx context.Context, projectID *int64, excludeGlobal bool) (slots []int, slotToChunk map[int]int64, err error) {
	scope := "(d.project_id IS ? OR d.project_id IS NULL)"
	if projectID != nil && excludeGlobal {
		scope = "(d.project_id = ?)"
	}
	rows, err := s.db.QueryContext(ctx, `SELECT v.slot, v.chunk_id
		FROM rag_vectors v
		JOIN rag_chunks c ON c.id = v.chunk_id
		JOIN rag_documents d ON d.id = c.doc_id
		WHERE v.valid = 1 AND `+scope+`
		ORDER BY v.slot ASC`, nullInt64(projectID))
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	slotToChunk = make(map[int]int64)
	for rows.Next() {
		var slot int
		var cid int64
		if err := rows.Scan(&slot, &cid); err != nil {
			return nil, nil, err
		}
		slots = append(slots, slot)
		slotToChunk[slot] = cid
	}
	return slots, slotToChunk, rows.Err()
}

// GetRAGChunkDetails 批量读取指定子块 ID 对应的子块、所属父块与文档元信息（结果按 chunkID 映射返回）。
func (s *Store) GetRAGChunkDetails(ctx context.Context, chunkIDs []int64) (map[int64]*RAGChunkHitDetail, error) {
	out := make(map[int64]*RAGChunkHitDetail, len(chunkIDs))
	if len(chunkIDs) == 0 {
		return out, nil
	}
	args := make([]any, len(chunkIDs))
	holders := make([]string, len(chunkIDs))
	for i, id := range chunkIDs {
		args[i] = id
		holders[i] = "?"
	}
	rows, err := s.db.QueryContext(ctx, `SELECT
		c.id, c.doc_id, c.parent_id, c.seq, c.start_rune, c.end_rune, c.content, c.created_at,
		p.id, p.doc_id, p.seq, p.start_rune, p.end_rune, p.content, p.created_at,
		d.id, d.project_id, d.title, d.file_name, d.rel_path, d.size_bytes, d.index_status, d.index_error, d.created_at, d.updated_at
		FROM rag_chunks c
		JOIN rag_chunks p ON p.id = c.parent_id
		JOIN rag_documents d ON d.id = c.doc_id
		WHERE c.kind = 'child' AND c.id IN (`+strings.Join(holders, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		child := &model.RAGChunk{Kind: model.RAGChunkChild}
		parent := &model.RAGChunk{Kind: model.RAGChunkParent}
		doc := &model.RAGDocument{}
		var parentID, projectID sql.NullInt64
		var idxStatus string
		if err := rows.Scan(
			&child.ID, &child.DocID, &parentID, &child.Seq, &child.StartRune, &child.EndRune, &child.Content, &child.CreatedAt,
			&parent.ID, &parent.DocID, &parent.Seq, &parent.StartRune, &parent.EndRune, &parent.Content, &parent.CreatedAt,
			&doc.ID, &projectID, &doc.Title, &doc.FileName, &doc.RelPath, &doc.SizeBytes, &idxStatus, &doc.IndexError, &doc.CreatedAt, &doc.UpdatedAt,
		); err != nil {
			return nil, mapErr(err)
		}
		child.ParentID = ptrI64(parentID)
		doc.ProjectID = ptrI64(projectID)
		doc.IndexStatus = model.RAGIndexStatus(idxStatus)
		out[child.ID] = &RAGChunkHitDetail{Doc: doc, Child: child, Parent: parent}
	}
	return out, rows.Err()
}

// FindBestChunkForKeyword 在某篇已分块文档的子块中找出最匹配关键字 kw 的那个子块及其所属父块。
// 供混合检索把「仅关键词召回」的文档也对齐到子块/父块粒度（FR-241、FR-247）；文档尚未分块时返回 nil。
func (s *Store) FindBestChunkForKeyword(ctx context.Context, docID int64, kw string) (*RAGChunkHitDetail, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT
		c.id, c.doc_id, c.parent_id, c.seq, c.start_rune, c.end_rune, c.content, c.created_at,
		p.id, p.doc_id, p.seq, p.start_rune, p.end_rune, p.content, p.created_at,
		d.id, d.project_id, d.title, d.file_name, d.rel_path, d.size_bytes, d.index_status, d.index_error, d.created_at, d.updated_at
		FROM rag_chunks c
		JOIN rag_chunks p ON p.id = c.parent_id
		JOIN rag_documents d ON d.id = c.doc_id
		WHERE c.doc_id = ? AND c.kind = 'child'
		ORDER BY p.seq ASC, c.seq ASC`, docID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	kr := []rune(strings.TrimSpace(kw))
	var first *RAGChunkHitDetail
	for rows.Next() {
		child := &model.RAGChunk{Kind: model.RAGChunkChild}
		parent := &model.RAGChunk{Kind: model.RAGChunkParent}
		doc := &model.RAGDocument{}
		var parentID, projectID sql.NullInt64
		var idxStatus string
		if err := rows.Scan(
			&child.ID, &child.DocID, &parentID, &child.Seq, &child.StartRune, &child.EndRune, &child.Content, &child.CreatedAt,
			&parent.ID, &parent.DocID, &parent.Seq, &parent.StartRune, &parent.EndRune, &parent.Content, &parent.CreatedAt,
			&doc.ID, &projectID, &doc.Title, &doc.FileName, &doc.RelPath, &doc.SizeBytes, &idxStatus, &doc.IndexError, &doc.CreatedAt, &doc.UpdatedAt,
		); err != nil {
			return nil, mapErr(err)
		}
		child.ParentID = ptrI64(parentID)
		doc.ProjectID = ptrI64(projectID)
		doc.IndexStatus = model.RAGIndexStatus(idxStatus)
		item := &RAGChunkHitDetail{Doc: doc, Child: child, Parent: parent}
		if first == nil {
			first = item
		}
		if len(kr) > 0 && findRunesFold([]rune(child.Content), kr, 0) >= 0 {
			return item, nil
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return first, nil
}

// ListRAGDocChunks 返回一篇文档的全部父块或子块（按序号升序），主要供测试与诊断验证父块拼接不变量。
func (s *Store) ListRAGDocChunks(ctx context.Context, docID int64, kind model.RAGChunkKind) ([]*model.RAGChunk, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, doc_id, kind, parent_id, seq, start_rune, end_rune, content, created_at
		FROM rag_chunks WHERE doc_id = ? AND kind = ? ORDER BY start_rune ASC, seq ASC, id ASC`, docID, string(kind))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.RAGChunk
	for rows.Next() {
		c := &model.RAGChunk{}
		var pid sql.NullInt64
		var k string
		if err := rows.Scan(&c.ID, &c.DocID, &k, &pid, &c.Seq, &c.StartRune, &c.EndRune, &c.Content, &c.CreatedAt); err != nil {
			return nil, mapErr(err)
		}
		c.Kind = model.RAGChunkKind(k)
		c.ParentID = ptrI64(pid)
		out = append(out, c)
	}
	return out, rows.Err()
}

// CompactRAGVectors 在解除映射后回收 vectors.bin 中已失效槽位占用的空间（data-model 2.5.1 节）。
// 若当前没有空洞（有效槽位数 == slot_count）则直接返回不做 IO。
// 应在进程启动阶段或独占写锁保护下调用。
func (s *Store) CompactRAGVectors(ctx context.Context, vf *ragvec.VectorFile) (compacted bool, err error) {
	if vf == nil {
		return false, nil
	}
	st, err := s.GetRAGIndexState(ctx)
	if err != nil || st.Dim <= 0 || st.SlotCount <= 0 {
		return false, err
	}
	if _, ok := vf.FileInfo(st.Dim, st.SlotCount); !ok {
		return false, nil
	}
	type slotRow struct {
		chunkID int64
		slot    int
	}
	rows, err := s.db.QueryContext(ctx, "SELECT chunk_id, slot FROM rag_vectors WHERE valid = 1 ORDER BY slot ASC")
	if err != nil {
		return false, err
	}
	var valid []slotRow
	var validSlots []int
	for rows.Next() {
		var r slotRow
		if err := rows.Scan(&r.chunkID, &r.slot); err != nil {
			rows.Close()
			return false, err
		}
		valid = append(valid, r)
		validSlots = append(validSlots, r.slot)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	if len(valid) == st.SlotCount {
		return false, nil
	}
	mapping, err := vf.Compact(st.Dim, validSlots)
	if err != nil {
		return false, err
	}
	err = s.InTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM rag_vectors WHERE valid = 0"); err != nil {
			return err
		}
		// valid 已按旧 slot 升序排列，且对每条记录恒有 newSlot <= oldSlot，按升序更新永不触发 UNIQUE(slot) 冲突。
		for _, r := range valid {
			newSlot := mapping[r.slot]
			if newSlot == r.slot {
				continue
			}
			if _, err := tx.ExecContext(ctx, "UPDATE rag_vectors SET slot = ? WHERE chunk_id = ?", newSlot, r.chunkID); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, "UPDATE rag_index_state SET slot_count = ? WHERE id = 1", len(valid))
		return err
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

// --- 内部事务辅助 ---

func countChildren(parents []ragvec.ParentChunk) int {
	n := 0
	for _, p := range parents {
		n += len(p.Children)
	}
	return n
}

func currentRAGIndexModelTx(ctx context.Context, tx *sql.Tx) (modelName string, hasVectors bool, err error) {
	var m sql.NullString
	if err := tx.QueryRowContext(ctx, "SELECT model FROM rag_index_state WHERE id = 1").Scan(&m); err != nil {
		return "", false, err
	}
	if m.Valid {
		modelName = m.String
	}
	var cnt int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM rag_vectors").Scan(&cnt); err != nil {
		return "", false, err
	}
	return modelName, cnt > 0, nil
}

func invalidateRAGVectorsTx(ctx context.Context, tx *sql.Tx, newModel string) (bool, error) {
	var prevModel sql.NullString
	var prevSlots int
	if err := tx.QueryRowContext(ctx, "SELECT model, slot_count FROM rag_index_state WHERE id = 1").Scan(&prevModel, &prevSlots); err != nil {
		return false, err
	}
	var vecCount int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM rag_vectors").Scan(&vecCount); err != nil {
		return false, err
	}
	hadIndex := vecCount > 0 || prevSlots > 0 || (prevModel.Valid && prevModel.String != "")

	if _, err := tx.ExecContext(ctx, "DELETE FROM rag_vectors"); err != nil {
		return false, err
	}
	var mVal any
	if strings.TrimSpace(newModel) != "" {
		mVal = strings.TrimSpace(newModel)
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE rag_index_state SET model = ?, dim = 0, slot_count = 0, built_at = 0 WHERE id = 1", mVal); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE rag_documents SET index_status = 'pending', index_error = '' WHERE index_status != 'pending' OR index_error != ''"); err != nil {
		return false, err
	}
	return hadIndex, nil
}

func docVectorSlotsTx(ctx context.Context, tx *sql.Tx, docID int64) ([]int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT v.slot FROM rag_vectors v
		JOIN rag_chunks c ON c.id = v.chunk_id
		WHERE c.doc_id = ? AND v.valid = 1`, docID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var slots []int
	for rows.Next() {
		var s int
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		slots = append(slots, s)
	}
	return slots, rows.Err()
}

func writeDocChunksAndVectorsTx(ctx context.Context, tx *sql.Tx, docID int64, parents []ragvec.ParentChunk,
	modelName string, dim int, slots []int, newSlotCount int, now int64) error {
	// 如果新分配的槽位里有残留的 valid=0 记录，先删掉避免触发 UNIQUE(slot)。
	for _, slot := range slots {
		if _, err := tx.ExecContext(ctx, "DELETE FROM rag_vectors WHERE slot = ? AND valid = 0", slot); err != nil {
			return err
		}
	}
	slotIdx := 0
	for _, p := range parents {
		res, err := tx.ExecContext(ctx, `INSERT INTO rag_chunks
			(doc_id, kind, parent_id, seq, start_rune, end_rune, content, created_at)
			VALUES (?, 'parent', NULL, ?, ?, ?, ?, ?)`,
			docID, p.Seq, p.StartRune, p.EndRune, p.Content, now)
		if err != nil {
			return mapErr(err)
		}
		parentID, _ := res.LastInsertId()
		for _, c := range p.Children {
			cRes, err := tx.ExecContext(ctx, `INSERT INTO rag_chunks
				(doc_id, kind, parent_id, seq, start_rune, end_rune, content, created_at)
				VALUES (?, 'child', ?, ?, ?, ?, ?, ?)`,
				docID, parentID, c.Seq, c.StartRune, c.EndRune, c.Content, now)
			if err != nil {
				return mapErr(err)
			}
			childID, _ := cRes.LastInsertId()
			if _, err := tx.ExecContext(ctx, `INSERT INTO rag_vectors (chunk_id, model, dim, slot, valid)
				VALUES (?, ?, ?, ?, 1)`,
				childID, modelName, dim, slots[slotIdx]); err != nil {
				return mapErr(err)
			}
			slotIdx++
		}
	}
	// 更新全局索引状态；纯空白文档（child=0 且 dim=0）时保留原有 dim 与 slot_count。
	if dim > 0 {
		_, err := tx.ExecContext(ctx, `UPDATE rag_index_state
			SET model = ?, dim = ?, slot_count = ?, built_at = ?
			WHERE id = 1`, modelName, dim, newSlotCount, now)
		return err
	}
	_, err := tx.ExecContext(ctx, "UPDATE rag_index_state SET model = ?, built_at = ? WHERE id = 1", modelName, now)
	return err
}

func excludeSlots(old, reused []int) []int {
	if len(old) == 0 {
		return nil
	}
	used := make(map[int]bool, len(reused))
	for _, s := range reused {
		used[s] = true
	}
	var out []int
	for _, s := range old {
		if !used[s] {
			out = append(out, s)
		}
	}
	sort.Ints(out)
	return out
}

// HighlightSnippet 导出给 admin 层的关键词片段生成与高亮（复用 store 内同一套 rune 折叠逻辑，保证风格一致）。
func HighlightSnippet(text, kw string) string {
	return around(text, kw)
}

// ContainsKeywordFold 报告 text 是否按 rune 大小写不敏感包含 kw。
func ContainsKeywordFold(text, kw string) bool {
	kr := []rune(strings.TrimSpace(kw))
	if len(kr) == 0 {
		return false
	}
	tr := []rune(text)
	for i := 0; i <= len(tr)-len(kr); i++ {
		ok := true
		for j := range kr {
			if unicode.ToLower(tr[i+j]) != unicode.ToLower(kr[j]) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}
