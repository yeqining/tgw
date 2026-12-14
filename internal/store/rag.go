package store

import (
	"context"
	"database/sql"
	"strings"
	"unicode"

	"tgw/internal/model"
)

// 本文件是本地知识库（specs/003-project-workspace data-model.md 2.5 节）。全文索引 rag_fts 由触发器随
// rag_documents 自动维护；这里只负责文档的增删改查与检索。

// RAGInput 是写入一篇文档的输入。ProjectID 为 nil 表示全局库。Content 是从文件抽出的纯文本。
type RAGInput struct {
	ProjectID *int64
	Title     string
	FileName  string
	RelPath   string
	Content   string
}

// RAGQuery 是一次检索：Q 是关键字；ProjectID 为 nil 时只检索全局库。
// ExcludeGlobal 为真且 ProjectID 非空时只检索该项目自身文档，不含全局库。
type RAGQuery struct {
	ProjectID     *int64
	Q             string
	Limit         int
	ExcludeGlobal bool
}

// ragMetaColumns 是不含正文的列清单（列表与检索结果用，正文按需再读）。
const ragMetaColumns = `id, project_id, title, file_name, rel_path, size_bytes, index_status, index_error, created_at, updated_at`

func scanRAGMeta(sc rowScanner, d *model.RAGDocument) error {
	var project sql.NullInt64
	var idxStatus string
	if err := sc.Scan(&d.ID, &project, &d.Title, &d.FileName, &d.RelPath, &d.SizeBytes,
		&idxStatus, &d.IndexError, &d.CreatedAt, &d.UpdatedAt); err != nil {
		return mapErr(err)
	}
	d.ProjectID = ptrI64(project)
	d.IndexStatus = model.RAGIndexStatus(idxStatus)
	return nil
}

// AddRAGDocument 写入一篇文档；全文索引由触发器同步。
func (s *Store) AddRAGDocument(ctx context.Context, in RAGInput) (*model.RAGDocument, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = strings.TrimSpace(in.FileName)
	}
	if title == "" {
		return nil, model.Invalid("文档标题不能为空")
	}
	now := s.Now()
	d := &model.RAGDocument{
		ProjectID: in.ProjectID, Title: title, FileName: strings.TrimSpace(in.FileName), RelPath: in.RelPath,
		Content: in.Content, SizeBytes: int64(len(in.Content)), IndexStatus: model.RAGIndexPending,
		CreatedAt: now, UpdatedAt: now,
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO rag_documents (project_id, title, file_name, rel_path, content, size_bytes, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		nullInt64(d.ProjectID), d.Title, d.FileName, d.RelPath, d.Content, d.SizeBytes, d.CreatedAt, d.UpdatedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	d.ID, _ = res.LastInsertId()
	return d, nil
}

// UpdateRAGDocument 修改一篇文档的标题与正文；全文索引由触发器重建该行。
// 正文变化后旧分块与旧向量不再有效，因此同时把索引状态重置为 pending 并移除旧分块。
func (s *Store) UpdateRAGDocument(ctx context.Context, d *model.RAGDocument) error {
	if strings.TrimSpace(d.Title) == "" {
		return model.Invalid("文档标题不能为空")
	}
	d.SizeBytes = int64(len(d.Content))
	d.UpdatedAt = s.Now()
	d.IndexStatus = model.RAGIndexPending
	d.IndexError = ""
	d.ChunkCount = 0
	return s.InTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE rag_documents
			SET title = ?, content = ?, size_bytes = ?, index_status = 'pending', index_error = '', updated_at = ?
			WHERE id = ?`,
			d.Title, d.Content, d.SizeBytes, d.UpdatedAt, d.ID)
		if err != nil {
			return mapErr(err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM rag_chunks WHERE doc_id = ?", d.ID)
		return err
	})
}

// DeleteRAGDocument 删除一篇文档；全文索引由触发器同步，分块与向量由外键级联删除。
func (s *Store) DeleteRAGDocument(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM rag_documents WHERE id = ?", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// GetRAGDocument 按主键读取一篇文档（含正文与子块计数）。
func (s *Store) GetRAGDocument(ctx context.Context, id int64) (*model.RAGDocument, error) {
	d := &model.RAGDocument{}
	var project sql.NullInt64
	var idxStatus string
	if err := s.db.QueryRowContext(ctx, "SELECT "+ragMetaColumns+", content FROM rag_documents WHERE id = ?", id).
		Scan(&d.ID, &project, &d.Title, &d.FileName, &d.RelPath, &d.SizeBytes,
			&idxStatus, &d.IndexError, &d.CreatedAt, &d.UpdatedAt, &d.Content); err != nil {
		return nil, mapErr(err)
	}
	d.ProjectID = ptrI64(project)
	d.IndexStatus = model.RAGIndexStatus(idxStatus)
	_ = s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM rag_chunks WHERE doc_id = ? AND kind = 'child'", d.ID).Scan(&d.ChunkCount)
	return d, nil
}

// ListRAGDocuments 列出知识库文档（不含正文），最近更新的在前。projectID 为 nil 时列全局库。
func (s *Store) ListRAGDocuments(ctx context.Context, projectID *int64) ([]*model.RAGDocument, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+ragMetaColumns+
		" FROM rag_documents WHERE project_id IS ? ORDER BY updated_at DESC, id DESC", nullInt64(projectID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.RAGDocument
	for rows.Next() {
		d := &model.RAGDocument{}
		if err := scanRAGMeta(rows, d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.fillRAGChunkCounts(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListAllRAGDocuments 返回全部知识库文档（项目库与全局库），最近更新的在前。
func (s *Store) ListAllRAGDocuments(ctx context.Context) ([]*model.RAGDocument, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+ragMetaColumns+" FROM rag_documents ORDER BY updated_at DESC, id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.RAGDocument
	for rows.Next() {
		d := &model.RAGDocument{}
		if err := scanRAGMeta(rows, d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.fillRAGChunkCounts(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) fillRAGChunkCounts(ctx context.Context, docs []*model.RAGDocument) error {
	if len(docs) == 0 {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, "SELECT doc_id, COUNT(*) FROM rag_chunks WHERE kind = 'child' GROUP BY doc_id")
	if err != nil {
		return err
	}
	defer rows.Close()
	counts := make(map[int64]int, len(docs))
	for rows.Next() {
		var docID int64
		var n int
		if err := rows.Scan(&docID, &n); err != nil {
			return err
		}
		counts[docID] = n
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, d := range docs {
		d.ChunkCount = counts[d.ID]
	}
	return nil
}

// RAGCountsByProject 返回各个项目的知识库文档数（不含全局库）。
func (s *Store) RAGCountsByProject(ctx context.Context) (map[int64]int, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT project_id, COUNT(*) FROM rag_documents WHERE project_id IS NOT NULL GROUP BY project_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var pid int64
		var n int
		if err := rows.Scan(&pid, &n); err != nil {
			return nil, err
		}
		out[pid] = n
	}
	return out, rows.Err()
}

// ftsMinRunes 是走全文索引的最短关键字长度（按字符计）。trigram 分词器至少要 3 个字符才能命中。
const ftsMinRunes = 3

// quoteFTS 把使用者的关键字包成 FTS5 的字符串字面量：内部的双引号翻倍，操作符一律按字面处理。
func quoteFTS(q string) string {
	return `"` + strings.ReplaceAll(q, `"`, `""`) + `"`
}

// SearchRAG 检索知识库（spec.md FR-229 到 FR-231）。
//   - 关键字 ≥ 3 个字符：走 FTS5（trigram 分词，中英文子串都能命中），按相关度排序，带高亮片段。
//   - 关键字 1–2 个字符：trigram 无法分词，降级为对标题与正文做 LIKE。
//   - 带项目：检索该项目的文档加全局库；不带项目：只检索全局库。
func (s *Store) SearchRAG(ctx context.Context, q RAGQuery) ([]*model.RAGSearchHit, error) {
	kw := strings.TrimSpace(q.Q)
	if kw == "" {
		return nil, nil
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	// project_id 为 NULL 的行是全局库；`IS ?` 对 NULL 也成立，所以无项目时只留下全局库。
	scope := "(project_id IS ? OR project_id IS NULL)"
	ftsScope := "(f.project_id IS ? OR f.project_id IS NULL)"
	if q.ProjectID != nil && q.ExcludeGlobal {
		scope = "(project_id = ?)"
		ftsScope = "(f.project_id = ?)"
	}
	pid := nullInt64(q.ProjectID)
	var rows *sql.Rows
	var err error
	if len([]rune(kw)) >= ftsMinRunes {
		// FTS5 trigram 负责倒排检索与 bm25 排序；片段统一在 Go 侧由 around() 生成，
		// 避免 trigram 分词器把每个 3 字滑窗算作一个 token 导致 snippet(..., N) 将长查询词拦腰截断。
		rows, err = s.db.QueryContext(ctx, `SELECT d.id, d.project_id, d.title, d.file_name, d.rel_path, d.size_bytes,
			d.index_status, d.index_error, d.created_at, d.updated_at, d.content
			FROM rag_fts f JOIN rag_documents d ON d.id = f.doc_id
			WHERE rag_fts MATCH ? AND `+ftsScope+`
			ORDER BY bm25(rag_fts), d.id LIMIT ?`, quoteFTS(kw), pid, limit)
	} else {
		pat := "%" + escapeLike(strings.ToLower(kw)) + "%"
		rows, err = s.db.QueryContext(ctx, "SELECT "+ragMetaColumns+", content FROM rag_documents WHERE "+
			"(LOWER(content) LIKE ? ESCAPE '\\' OR LOWER(title) LIKE ? ESCAPE '\\') AND "+scope+
			" ORDER BY updated_at DESC, id DESC LIMIT ?", pat, pat, pid, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.RAGSearchHit
	rank := 1
	for rows.Next() {
		d := &model.RAGDocument{}
		var project sql.NullInt64
		var idxStatus string
		var content string
		if err := rows.Scan(&d.ID, &project, &d.Title, &d.FileName, &d.RelPath, &d.SizeBytes,
			&idxStatus, &d.IndexError, &d.CreatedAt, &d.UpdatedAt, &content); err != nil {
			return nil, mapErr(err)
		}
		d.ProjectID = ptrI64(project)
		d.IndexStatus = model.RAGIndexStatus(idxStatus)
		out = append(out, &model.RAGSearchHit{Doc: d, Snippet: around(content, kw), Rank: rank})
		rank++
	}
	return out, rows.Err()
}

// around 从正文里找到关键字（按字符做大小写不敏感匹配，避免 Unicode 变长大小写导致下标偏移），
// 截取前后上下文并用与 FTS5 一致的 [命中词] 标记包裹窗口内所有命中项；前后有省略时补上「…」。
// 正文里未命中（例如仅标题命中）时返回正文开头。
func around(text, kw string) string {
	tr := []rune(text)
	kr := []rune(kw)
	if len(tr) == 0 {
		return ""
	}
	hit := findRunesFold(tr, kr, 0)
	if hit < 0 {
		if len(tr) <= snippetPadRunes*2 {
			return text
		}
		return string(tr[:snippetPadRunes*2]) + "…"
	}
	winStart := hit - snippetPadRunes
	if winStart < 0 {
		winStart = 0
	}
	winEnd := hit + len(kr) + snippetPadRunes
	if winEnd > len(tr) {
		winEnd = len(tr)
	}
	window := tr[winStart:winEnd]

	var b strings.Builder
	if winStart > 0 {
		b.WriteString("…")
	}
	pos := 0
	for pos < len(window) {
		m := findRunesFold(window, kr, pos)
		if m < 0 {
			b.WriteString(string(window[pos:]))
			break
		}
		b.WriteString(string(window[pos:m]))
		b.WriteByte('[')
		b.WriteString(string(window[m : m+len(kr)]))
		b.WriteByte(']')
		pos = m + len(kr)
	}
	if winEnd < len(tr) {
		b.WriteString("…")
	}
	return b.String()
}

// findRunesFold 从 from 开始在 hay 中查找 needle（按 rune 忽略大小写），未找到返回 -1。
func findRunesFold(hay, needle []rune, from int) int {
	if len(needle) == 0 || from < 0 || from+len(needle) > len(hay) {
		return -1
	}
	limit := len(hay) - len(needle)
	for i := from; i <= limit; i++ {
		matched := true
		for j := range needle {
			if unicode.ToLower(hay[i+j]) != unicode.ToLower(needle[j]) {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}

// snippetPadRunes 是降级检索的片段在命中词前后各取的字符数。
const snippetPadRunes = 32
