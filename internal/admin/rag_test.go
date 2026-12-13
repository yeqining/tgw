package admin

import (
	"testing"

	"tgw/internal/model"
	"tgw/internal/workspace"
)

func TestRAGFileScopeNeverFallsBackToGlobal(t *testing.T) {
	pid := int64(42)
	noLookup := func(int64) (string, bool) { return "", false }
	hitLookup := func(int64) (string, bool) { return "proj-uuid-1", true }

	cases := []struct {
		name   string
		doc    *model.RAGDocument
		lookup func(int64) (string, bool)
		want   string
	}{
		{
			name:   "全局文档返回 global",
			doc:    &model.RAGDocument{ProjectID: nil, RelPath: "global/a.md"},
			lookup: noLookup,
			want:   workspace.GlobalRAG,
		},
		{
			name:   "项目文档查到项目时返回项目 UUID",
			doc:    &model.RAGDocument{ProjectID: &pid, RelPath: "proj-uuid-1/a.md"},
			lookup: hitLookup,
			want:   "proj-uuid-1",
		},
		{
			name:   "项目已删时从 relPath 提取项目 UUID",
			doc:    &model.RAGDocument{ProjectID: &pid, RelPath: "proj-uuid-old/a.md"},
			lookup: noLookup,
			want:   "proj-uuid-old",
		},
		{
			name:   "项目已删且 relPath 无有效 UUID 时绝不回落到 global",
			doc:    &model.RAGDocument{ProjectID: &pid, RelPath: ""},
			lookup: noLookup,
			want:   "",
		},
		{
			name:   "项目已删且 relPath 异常指向 global 时拒绝回落",
			doc:    &model.RAGDocument{ProjectID: &pid, RelPath: "global/a.md"},
			lookup: noLookup,
			want:   "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ragFileScope(tc.doc, tc.lookup); got != tc.want {
				t.Errorf("ragFileScope() = %q, want %q", got, tc.want)
			}
		})
	}
}
