package ragvec

import (
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

// checkInvariants 校验 Split 的全部约定：父块拼接等于原文、每块不超长、子块落在父块内且内容等于原文切片、
// 相邻子块重叠不少于 Overlap、子块覆盖父块首尾（首尾不是纯空白时）。
func checkInvariants(t *testing.T, text string, opt SplitOptions, parents []ParentChunk) {
	t.Helper()
	var joined strings.Builder
	for _, p := range parents {
		joined.WriteString(p.Content)
		r := []rune(text)
		if p.Content != string(r[p.StartRune:p.EndRune]) {
			t.Fatalf("父块 %d 的内容与原文切片不一致", p.Seq)
		}
		if p.EndRune-p.StartRune > opt.ParentSize {
			t.Fatalf("父块 %d 长度 %d 超过上限 %d", p.Seq, p.EndRune-p.StartRune, opt.ParentSize)
		}
		if len(p.Children) == 0 {
			t.Fatalf("父块 %d 没有任何子块", p.Seq)
		}
		for i, c := range p.Children {
			if c.Seq != i {
				t.Fatalf("父块 %d 的子块序号应为 %d，得到 %d", p.Seq, i, c.Seq)
			}
			if c.StartRune < p.StartRune || c.EndRune > p.EndRune || c.StartRune >= c.EndRune {
				t.Fatalf("子块 %d/%d 越出父块范围：[%d, %d) 对 [%d, %d)", p.Seq, i, c.StartRune, c.EndRune, p.StartRune, p.EndRune)
			}
			if c.EndRune-c.StartRune > opt.ChildSize*2 {
				t.Fatalf("子块 %d/%d 长度 %d 明显超过目标 %d", p.Seq, i, c.EndRune-c.StartRune, opt.ChildSize)
			}
			if c.Content != string(r[c.StartRune:c.EndRune]) {
				t.Fatalf("子块 %d/%d 的内容与原文切片不一致", p.Seq, i)
			}
			if strings.TrimSpace(c.Content) == "" {
				t.Fatalf("子块 %d/%d 只含空白，应当被丢弃", p.Seq, i)
			}
			if i > 0 {
				prev := p.Children[i-1]
				if c.StartRune >= prev.EndRune {
					t.Fatalf("子块 %d/%d 与前一块没有重叠：[%d, %d) 对 [%d, %d)", p.Seq, i, prev.StartRune, prev.EndRune, c.StartRune, c.EndRune)
				}
				if overlap := prev.EndRune - c.StartRune; overlap < opt.Overlap {
					t.Fatalf("子块 %d/%d 的重叠 %d 少于 %d", p.Seq, i, overlap, opt.Overlap)
				}
				if c.StartRune <= prev.StartRune {
					t.Fatalf("子块 %d/%d 没有向前推进", p.Seq, i)
				}
			}
		}
		if first, last := p.Children[0], p.Children[len(p.Children)-1]; strings.TrimSpace(p.Content) != "" {
			if first.StartRune != p.StartRune || last.EndRune != p.EndRune {
				t.Fatalf("父块 %d 的子块未覆盖首尾：首个 [%d, %d)，末个 [%d, %d)，父块 [%d, %d)",
					p.Seq, first.StartRune, first.EndRune, last.StartRune, last.EndRune, p.StartRune, p.EndRune)
			}
		}
	}
	if joined.String() != text {
		t.Fatalf("父块拼接不等于原文：拼接长度 %d，原文长度 %d", len([]rune(joined.String())), len([]rune(text)))
	}
	var prevEnd int
	for _, p := range parents {
		if p.StartRune != prevEnd {
			t.Fatalf("父块 %d 的起点 %d 与上一块的终点 %d 不相接", p.Seq, p.StartRune, prevEnd)
		}
		prevEnd = p.EndRune
	}
	if prevEnd != len([]rune(text)) {
		t.Fatalf("父块总终点 %d 不等于原文长度 %d", prevEnd, len([]rune(text)))
	}
}

func TestSplitMarkdownDocument(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&b, "## 第 %d 节：迁移规范\n\n", i)
		for j := 0; j < 12; j++ {
			fmt.Fprintf(&b, "这是第 %d 节的第 %d 句话。迁移之前要先备份！回滚的步骤是什么？包括 docs/ 与 data/ 目录；见 README.md 的说明。\n", i, j)
		}
		b.WriteString("\n")
	}
	text := b.String()
	opt := SplitOptions{ParentSize: 800, ChildSize: 120, Overlap: 30}
	parents, err := Split(text, opt)
	if err != nil {
		t.Fatal(err)
	}
	if len(parents) < 10 {
		t.Fatalf("应切出多个父块，得到 %d", len(parents))
	}
	checkInvariants(t, text, opt, parents)
	// 段落边界优先：绝大多数父块应以换行结束（段落末尾）。
	atLineEnd := 0
	for _, p := range parents {
		if strings.HasSuffix(p.Content, "\n") {
			atLineEnd++
		}
	}
	if atLineEnd < len(parents)-1 {
		t.Fatalf("父块应优先在行边界上切：%d/%d 以换行结束", atLineEnd, len(parents))
	}
	// 标题边界优先：不应把 "## 第 N 节" 孤立留在父块末尾、与它下面的正文割裂。
	for _, p := range parents {
		trimmed := strings.TrimRight(p.Content, " \t\r\n")
		lastNL := strings.LastIndexByte(trimmed, '\n')
		lastLine := trimmed
		if lastNL >= 0 {
			lastLine = trimmed[lastNL+1:]
		}
		if strings.HasPrefix(lastLine, "## ") {
			t.Fatalf("标题 %q 不应孤立落在父块末尾（父块 %d）", lastLine, p.Seq)
		}
	}
}

func TestSplitEnglishSentences(t *testing.T) {
	text := "# Rollback guide\n\nAlways back up before migrating. Version 1.2 adds e.g. new columns!\n" +
		"Can we roll back? Yes; follow the steps below.\n\n## Steps\n\nDrop the column. Recreate the index.\n\nDone.\n"
	opt := SplitOptions{ParentSize: 100, ChildSize: 60, Overlap: 20}
	parents, err := Split(text, opt)
	if err != nil {
		t.Fatal(err)
	}
	checkInvariants(t, text, opt, parents)
	for _, p := range parents {
		for _, c := range p.Children {
			// 英文句点后面紧跟字母或数字时不是句末：v1.2 与 e.g. 不能被切开
			if strings.Contains(c.Content, ". ") || !strings.Contains(c.Content, ".") {
				continue
			}
			if strings.HasSuffix(c.Content, "Version 1.") || strings.HasSuffix(c.Content, "e.") {
				t.Fatalf("句子在版本号或缩写中间被切开：%q", c.Content)
			}
		}
	}
}

func TestSplitLongSingleLine(t *testing.T) {
	// 没有任何换行与标点的超长文本：父块按固定长度硬切，子块同理。
	text := strings.Repeat("字", 10000)
	opt := SplitOptions{ParentSize: 2000, ChildSize: 300, Overlap: 50}
	parents, err := Split(text, opt)
	if err != nil {
		t.Fatal(err)
	}
	if len(parents) != 5 {
		t.Fatalf("10000 字应切成 5 个父块，得到 %d", len(parents))
	}
	checkInvariants(t, text, opt, parents)
	for _, p := range parents {
		for _, c := range p.Children {
			if c.EndRune-c.StartRune > opt.ChildSize {
				t.Fatalf("硬切的子块长度 %d 超过 %d", c.EndRune-c.StartRune, opt.ChildSize)
			}
		}
	}
}

func TestSplitSmallAndEmpty(t *testing.T) {
	if ps, err := Split("", DefaultSplitOptions()); err != nil || ps != nil {
		t.Fatalf("空正文应返回 nil：%v %v", ps, err)
	}
	text := "只有一句话的短文档。"
	ps, err := Split(text, DefaultSplitOptions())
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 || len(ps[0].Children) != 1 || ps[0].Children[0].Content != text {
		t.Fatalf("短文档应只有一个父块与一个子块：%+v %+v", ps[0], ps[0].Children)
	}
	// 只有空白：父块照存（拼接仍等于原文），但没有值得嵌入的子块。
	ps, err = Split("\n\n   \n", DefaultSplitOptions())
	if err != nil {
		t.Fatal(err)
	}
	checkInvariantsWhitespace(t, ps)
}

func checkInvariantsWhitespace(t *testing.T, ps []ParentChunk) {
	t.Helper()
	var joined strings.Builder
	for _, p := range ps {
		joined.WriteString(p.Content)
		for _, c := range p.Children {
			if strings.TrimSpace(c.Content) != "" {
				t.Fatalf("纯空白父块不应产生子块：%q", c.Content)
			}
		}
	}
	if joined.String() != "\n\n   \n" {
		t.Fatalf("父块拼接不等于原文：%q", joined.String())
	}
}

func TestSplitTrailingFragmentMerged(t *testing.T) {
	// 父块末尾只剩很短的一句时并入前一个子块，而不是单独成块。
	text := strings.Repeat("这是一段正好六十个字符长度的句子，用来把子块填满到目标长度上限附近。", 5) + "尾。"
	opt := SplitOptions{ParentSize: 2000, ChildSize: 200, Overlap: 30}
	ps, err := Split(text, opt)
	if err != nil {
		t.Fatal(err)
	}
	checkInvariants(t, text, opt, ps)
	last := ps[0].Children[len(ps[0].Children)-1]
	if !strings.HasSuffix(last.Content, "尾。") {
		t.Fatalf("最后一个子块应覆盖到父块末尾：%q", last.Content)
	}
	for _, c := range ps[0].Children[:len(ps[0].Children)-1] {
		if c.EndRune-c.StartRune < opt.ChildSize/4 {
			t.Fatalf("不应留下很小的碎片子块：%q", c.Content)
		}
	}
}

func TestSplitRandomText(t *testing.T) {
	rng := rand.New(rand.NewSource(20261214))
	alphabet := []rune("汉字测试换行\n\n标点。！？；abcdefg .!?; 0123 \t")
	for round := 0; round < 60; round++ {
		n := rng.Intn(6000)
		r := make([]rune, n)
		for i := range r {
			r[i] = alphabet[rng.Intn(len(alphabet))]
		}
		text := string(r)
		opt := SplitOptions{ParentSize: 1 + rng.Intn(900), ChildSize: 1 + rng.Intn(300), Overlap: rng.Intn(60)}
		if opt.ChildSize > opt.ParentSize {
			opt.ChildSize = opt.ParentSize
		}
		if opt.Overlap >= opt.ChildSize {
			opt.Overlap = opt.ChildSize / 2
		}
		ps, err := Split(text, opt)
		if err != nil {
			t.Fatalf("第 %d 轮：参数 %+v 报错 %v", round, opt, err)
		}
		var joined strings.Builder
		for _, p := range ps {
			joined.WriteString(p.Content)
			if p.EndRune-p.StartRune > opt.ParentSize {
				t.Fatalf("第 %d 轮：父块超长", round)
			}
			for i, c := range p.Children {
				if c.StartRune < p.StartRune || c.EndRune > p.EndRune || c.StartRune >= c.EndRune {
					t.Fatalf("第 %d 轮：子块越界 %+v", round, c)
				}
				if strings.TrimSpace(c.Content) == "" {
					t.Fatalf("第 %d 轮：空白子块未被丢弃", round)
				}
				if i > 0 {
					prev := p.Children[i-1]
					if c.StartRune <= prev.StartRune || c.StartRune+opt.ChildSize < prev.EndRune {
						// 允许重叠多于 Overlap（按句首对齐），但不允许不前进或整块重复
						t.Fatalf("第 %d 轮：子块重叠异常 prev=[%d,%d) cur=[%d,%d)", round, prev.StartRune, prev.EndRune, c.StartRune, c.EndRune)
					}
				}
			}
		}
		if joined.String() != text {
			t.Fatalf("第 %d 轮：父块拼接不等于原文", round)
		}
	}
}

func TestSplitRejectsBadOptions(t *testing.T) {
	for _, opt := range []SplitOptions{
		{ParentSize: 0, ChildSize: 10, Overlap: 1},
		{ParentSize: 100, ChildSize: 0, Overlap: 1},
		{ParentSize: 100, ChildSize: 200, Overlap: 1},
		{ParentSize: 100, ChildSize: 50, Overlap: 50},
		{ParentSize: 100, ChildSize: 50, Overlap: -1},
	} {
		if _, err := Split("正文", opt); !errors.Is(err, ErrBadOptions) {
			t.Errorf("参数 %+v 应报 ErrBadOptions，得到 %v", opt, err)
		}
	}
	if _, err := Split("正文", DefaultSplitOptions()); err != nil {
		t.Errorf("默认参数应合法：%v", err)
	}
}
