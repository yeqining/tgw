package model

import "testing"

func TestRAGTypesAndValidation(t *testing.T) {
	if !RAGModelEmbedding.Valid() || !RAGModelRerank.Valid() || RAGModelKind("chat").Valid() {
		t.Fatalf("RAGModelKind.Valid 行为异常")
	}
	if !RAGChunkParent.Valid() || !RAGChunkChild.Valid() || RAGChunkKind("leaf").Valid() {
		t.Fatalf("RAGChunkKind.Valid 行为异常")
	}
	for _, s := range []RAGIndexStatus{RAGIndexPending, RAGIndexIndexed, RAGIndexFailed, RAGIndexSkipped} {
		if !s.Valid() {
			t.Fatalf("RAGIndexStatus(%q) 应合法", s)
		}
	}
	if RAGIndexStatus("unknown").Valid() {
		t.Fatalf("未知 RAGIndexStatus 不应合法")
	}

	u, m, err := ValidateRAGModelConfig(RAGModelEmbedding, "https://api.example.com/v1/", " BAAI/bge-m3:latest ")
	if err != nil {
		t.Fatalf("合法配置不应报错：%v", err)
	}
	if u != "https://api.example.com/v1" || m != "BAAI/bge-m3:latest" {
		t.Fatalf("规范化结果不对：url=%q model=%q", u, m)
	}

	if _, _, err := ValidateRAGModelConfig("bad", "https://api.example.com/v1", "m"); !IsValidation(err) {
		t.Errorf("非法 kind 应报 ValidationError，得到 %v", err)
	}
	if _, _, err := ValidateRAGModelConfig(RAGModelRerank, "ftp://bad", "m"); !IsValidation(err) {
		t.Errorf("非 http/https 地址应报 ValidationError，得到 %v", err)
	}
	if _, _, err := ValidateRAGModelConfig(RAGModelRerank, "https://api.example.com/v1", "   "); !IsValidation(err) {
		t.Errorf("空模型名应报 ValidationError，得到 %v", err)
	}
	if _, _, err := ValidateRAGModelConfig(RAGModelRerank, "https://api.example.com/v1", "bad model"); !IsValidation(err) {
		t.Errorf("含空格模型名应报 ValidationError，得到 %v", err)
	}

	if err := ValidateRAGChunkParams(DefaultRAGParentRunes, DefaultRAGChildRunes, DefaultRAGOverlapRunes); err != nil {
		t.Errorf("默认分块参数应合法：%v", err)
	}
	if err := ValidateRAGChunkParams(100, 200, 10); !IsValidation(err) {
		t.Errorf("子块大于父块应报错，得到 %v", err)
	}
	if err := ValidateRAGChunkParams(2000, 300, 300); !IsValidation(err) {
		t.Errorf("重叠等于子块应报错，得到 %v", err)
	}
	if err := ValidateRAGChunkParams(2000, 300, -1); !IsValidation(err) {
		t.Errorf("负重叠应报错，得到 %v", err)
	}
}
