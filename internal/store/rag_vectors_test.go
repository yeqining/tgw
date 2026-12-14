package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"tgw/internal/model"
	"tgw/internal/ragvec"
)

func TestRAGModelConfigEncryptionAndInvalidation(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()

	// 初始未配置。
	view, err := s.GetRAGModelConfigView(ctx, model.RAGModelEmbedding)
	if err != nil || view.Configured || view.KeySet {
		t.Fatalf("初始嵌入配置应为空：%+v err=%v", view, err)
	}

	// 保存嵌入配置并验证 AES-256-GCM 加密与掩码。
	const secret = "sk-rag-embed-secret-1234"
	view, inv, err := s.SaveRAGModelConfig(ctx, model.RAGModelEmbedding, model.RAGModelConfigInput{
		BaseURL: "https://api.example.com/v1/",
		Model:   "text-embedding-3-small",
		APIKey:  secret,
	})
	if err != nil {
		t.Fatalf("保存嵌入配置失败：%v", err)
	}
	if inv {
		t.Errorf("首次配置且无旧向量时不应标记 vectorsInvalidated")
	}
	if !view.Configured || !view.KeySet || view.BaseURL != "https://api.example.com/v1" || view.KeyHint != "…1234" {
		t.Fatalf("返回视图不对：%+v", view)
	}
	// 数据库 settings 表内绝不能出现明文 Key。
	var rawCt string
	if err := s.DB().QueryRowContext(ctx, "SELECT value FROM settings WHERE key = 'rag.embedding.apiKeyCt'").Scan(&rawCt); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rawCt, secret) {
		t.Fatalf("数据库密文不能包含明文 Key")
	}

	// 内部读取应能正确解密。
	cfg, view2, err := s.GetRAGModelConfig(ctx, model.RAGModelEmbedding)
	if err != nil || cfg.APIKey != secret || !view2.Configured {
		t.Fatalf("解密嵌入配置失败：cfg=%+v view=%+v err=%v", cfg, view2, err)
	}

	// 修改 BaseURL 但省略 apiKey：应保留原有加密凭据。
	view, inv, err = s.SaveRAGModelConfig(ctx, model.RAGModelEmbedding, model.RAGModelConfigInput{
		BaseURL: "https://mirror.example.com/v1",
		Model:   "text-embedding-3-small",
		APIKey:  "",
	})
	if err != nil || inv || !view.KeySet || view.KeyHint != "…1234" {
		t.Fatalf("省略 apiKey 更新失败：view=%+v inv=%v err=%v", view, inv, err)
	}
	cfg, _, err = s.GetRAGModelConfig(ctx, model.RAGModelEmbedding)
	if err != nil || cfg.APIKey != secret {
		t.Fatalf("省略 apiKey 后原密钥应保持不变：got=%q err=%v", cfg.APIKey, err)
	}

	// 写入一篇带分块和向量的文档，然后更换嵌入模型名，验证向量作废但分块保留（FR-243、data-model 2.5.1）。
	parents, err := ragvec.Split("第一段关于数据库连接池。\n\n第二段关于迁移回滚。", ragvec.SplitOptions{ParentSize: 100, ChildSize: 30, Overlap: 5})
	if err != nil {
		t.Fatal(err)
	}
	slots, newTotal, err := s.PlanRAGSlots(ctx, countChildren(parents))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := s.AddRAGDocumentWithIndex(ctx, RAGInput{
		Title: "规范", FileName: "spec.md", RelPath: "global/spec.md",
		Content: "第一段关于数据库连接池。\n\n第二段关于迁移回滚。",
	}, parents, "text-embedding-3-small", 4, slots, newTotal)
	if err != nil {
		t.Fatalf("写入带索引文档失败：%v", err)
	}

	_, inv, err = s.SaveRAGModelConfig(ctx, model.RAGModelEmbedding, model.RAGModelConfigInput{
		BaseURL: "https://mirror.example.com/v1",
		Model:   "BAAI/bge-m3",
	})
	if err != nil || !inv {
		t.Fatalf("更换嵌入模型应作废旧向量：inv=%v err=%v", inv, err)
	}
	stats, err := s.GetRAGDocStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.ValidChunks != 0 || stats.Pending != 1 || stats.Indexed != 0 {
		t.Fatalf("更换模型后向量应清零且文档回到 pending：%+v", stats)
	}
	// rag_chunks 应保留。
	pChunks, err := s.ListRAGDocChunks(ctx, doc.ID, model.RAGChunkParent)
	if err != nil || len(pChunks) == 0 {
		t.Fatalf("更换模型后父块应保留：len=%d err=%v", len(pChunks), err)
	}

	// 重排模型配置独立存储与清除，互不干扰。
	rView, rInv, err := s.SaveRAGModelConfig(ctx, model.RAGModelRerank, model.RAGModelConfigInput{
		BaseURL: "https://rerank.example.com/v1",
		Model:   "BAAI/bge-reranker-v2-m3",
		APIKey:  "sk-rerank-9999",
	})
	if err != nil || rInv || !rView.Configured || rView.KeyHint != "…9999" {
		t.Fatalf("保存重排配置失败：view=%+v inv=%v err=%v", rView, rInv, err)
	}
	rView, _, err = s.SaveRAGModelConfig(ctx, model.RAGModelRerank, model.RAGModelConfigInput{Clear: true})
	if err != nil || rView.Configured || rView.KeySet {
		t.Fatalf("清除重排配置失败：%+v err=%v", rView, err)
	}
	// 嵌入配置仍保留。
	eView, err := s.GetRAGModelConfigView(ctx, model.RAGModelEmbedding)
	if err != nil || !eView.Configured || eView.Model != "BAAI/bge-m3" {
		t.Fatalf("清除重排不应影响嵌入配置：%+v err=%v", eView, err)
	}
}

func TestRAGChunksVectorsLifecycleAndCompact(t *testing.T) {
	s, _, _ := newTestStore(t)
	ctx := context.Background()
	vf := ragvec.OpenVectorFile(filepath.Join(t.TempDir(), "vectors.bin"), 0, 0)
	t.Cleanup(func() { _ = vf.Close() })

	p, err := s.CreateProject(ctx, ProjectInput{Name: "语义项目", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	opt := ragvec.SplitOptions{ParentSize: 120, ChildSize: 40, Overlap: 8}

	// 写入全局文档 d1 与项目文档 d2。
	text1 := "全局规范文档。包含认证协议与密钥轮换步骤。"
	p1, _ := ragvec.Split(text1, opt)
	n1 := countChildren(p1)
	slots1, total1, err := s.PlanRAGSlots(ctx, n1)
	if err != nil {
		t.Fatal(err)
	}
	vecs1 := make([][]float32, n1)
	for i := range vecs1 {
		vecs1[i] = []float32{1, 0, 0, float32(i)}
	}
	if err := vf.WriteSlots(4, slots1, vecs1, total1); err != nil {
		t.Fatal(err)
	}
	d1, err := s.AddRAGDocumentWithIndex(ctx, RAGInput{
		Title: "全局规范", FileName: "g.md", RelPath: "global/g.md", Content: text1,
	}, p1, "embed-m1", 4, slots1, total1)
	if err != nil {
		t.Fatal(err)
	}

	text2 := "项目架构文档。详细说明如何回滚已执行的数据库迁移以及清理缓存。"
	p2, _ := ragvec.Split(text2, opt)
	n2 := countChildren(p2)
	slots2, total2, err := s.PlanRAGSlots(ctx, n2)
	if err != nil {
		t.Fatal(err)
	}
	vecs2 := make([][]float32, n2)
	for i := range vecs2 {
		vecs2[i] = []float32{0, 1, 0, float32(i)}
	}
	if err := vf.WriteSlots(4, slots2, vecs2, total2); err != nil {
		t.Fatal(err)
	}
	d2, err := s.AddRAGDocumentWithIndex(ctx, RAGInput{
		ProjectID: &p.ID, Title: "架构", FileName: "arch.md", RelPath: p.UUID + "/arch.md", Content: text2,
	}, p2, "embed-m1", 4, slots2, total2)
	if err != nil {
		t.Fatal(err)
	}

	// 一致性与作用域槽位校验。
	ok, err := s.CheckRAGVectorConsistency(ctx)
	if err != nil || !ok {
		t.Fatalf("元数据应自洽：ok=%v err=%v", ok, err)
	}
	gSlots, _, err := s.ListValidRAGVectorSlots(ctx, nil, false)
	if err != nil || len(gSlots) != n1 {
		t.Fatalf("仅全局库应返回 %d 个槽位，得到 %v err=%v", n1, gSlots, err)
	}
	bothSlots, slotMap, err := s.ListValidRAGVectorSlots(ctx, &p.ID, false)
	if err != nil || len(bothSlots) != n1+n2 {
		t.Fatalf("项目+全局应返回 %d 个槽位，得到 %v err=%v", n1+n2, bothSlots, err)
	}
	onlyProj, _, err := s.ListValidRAGVectorSlots(ctx, &p.ID, true)
	if err != nil || len(onlyProj) != n2 {
		t.Fatalf("仅项目应返回 %d 个槽位，得到 %v err=%v", n2, onlyProj, err)
	}

	// GetRAGChunkDetails 与 FindBestChunkForKeyword。
	cid := slotMap[slots2[0]]
	details, err := s.GetRAGChunkDetails(ctx, []int64{cid})
	if err != nil || details[cid] == nil || details[cid].Parent.Content != text2 || details[cid].Doc.ID != d2.ID {
		t.Fatalf("子块详情反查父块失败：%+v err=%v", details[cid], err)
	}
	best, err := s.FindBestChunkForKeyword(ctx, d2.ID, "数据库迁移")
	if err != nil || best == nil || !strings.Contains(best.Child.Content, "数据库迁移") {
		t.Fatalf("按关键字定位子块失败：%+v err=%v", best, err)
	}

	// 删除全局文档 d1：释放槽位、原地清零文件不缩短，槽位随后被新文档复用，Compact 也能正确紧缩。
	freed, dim, err := s.DeleteRAGDocumentWithSlots(ctx, d1.ID)
	if err != nil || dim != 4 || len(freed) != n1 {
		t.Fatalf("删除文档释放槽位不对：freed=%v dim=%d err=%v", freed, dim, err)
	}
	if err := vf.ZeroSlots(dim, freed); err != nil {
		t.Fatal(err)
	}
	st, err := s.GetRAGIndexState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// 删除文档后 slot_count 仍为 total2，文件长度仍匹配。
	if _, fileOK := vf.FileInfo(st.Dim, st.SlotCount); !fileOK {
		t.Fatalf("原地清零后向量文件仍应保持健康：state=%+v", st)
	}

	// 紧凑整理：把 d2 的槽位前移到从 0 开始，slot_count 缩减到 n2。
	compacted, err := s.CompactRAGVectors(ctx, vf)
	if err != nil || !compacted {
		t.Fatalf("有空闲槽位时应触发紧凑整理：compacted=%v err=%v", compacted, err)
	}
	st2, err := s.GetRAGIndexState(ctx)
	if err != nil || st2.SlotCount != n2 {
		t.Fatalf("紧凑后 slot_count 应等于 %d：%+v err=%v", n2, st2, err)
	}
	if _, fileOK := vf.FileInfo(st2.Dim, st2.SlotCount); !fileOK {
		t.Fatalf("紧凑后向量文件应健康")
	}
	// 检索仍能命中 d2。
	remSlots, remMap, err := s.ListValidRAGVectorSlots(ctx, &p.ID, true)
	if err != nil || len(remSlots) != n2 {
		t.Fatalf("紧凑后槽位不对：%v err=%v", remSlots, err)
	}
	top, err := vf.SearchTopK(st2.Dim, st2.SlotCount, []float32{0, 1, 0, 0}, remSlots, 1)
	if err != nil || len(top) != 1 {
		t.Fatalf("紧凑后向量检索失败：%+v err=%v", top, err)
	}
	det2, err := s.GetRAGChunkDetails(ctx, []int64{remMap[top[0].Slot]})
	if err != nil || det2[remMap[top[0].Slot]].Doc.ID != d2.ID {
		t.Fatalf("紧凑后命中的文档应仍为 d2")
	}

	// MarkRAGDocIndexFailed 应记录错误并清理残余分块与向量。
	freed2, err := s.MarkRAGDocIndexFailed(ctx, d2.ID, "嵌入服务超时")
	if err != nil || len(freed2) != n2 {
		t.Fatalf("标记失败应释放旧槽位：freed=%v err=%v", freed2, err)
	}
	gotDoc, err := s.GetRAGDocument(ctx, d2.ID)
	if err != nil || gotDoc.IndexStatus != model.RAGIndexFailed || gotDoc.IndexError != "嵌入服务超时" || gotDoc.ChunkCount != 0 {
		t.Fatalf("标记失败后文档状态不对：%+v err=%v", gotDoc, err)
	}
}
