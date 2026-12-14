// Package ragvec 是知识库语义检索的纯计算层（specs/003-project-workspace/plan.md 2.1 节）：
// 父子分块器、向量文件的映射读写、槽位分配、余弦相似度，以及嵌入与重排的 HTTP 客户端。
// 它只依赖标准库与 golang.org/x/sys，不依赖 store / admin / scheduler，也不读写数据库。
package ragvec

import (
	"fmt"
	"strings"
	"unicode"
)

// 本文件是父子分块器（spec.md FR-239；data-model.md 2.5.1 节）。
// 「存小查大」：父块是原样存储的连续原文，子块是父块内被嵌入与检索的片段。

// SplitOptions 是分块参数，长度一律按 Unicode 字符（rune）计。
type SplitOptions struct {
	// ParentSize 是父块的目标长度上限。
	ParentSize int
	// ChildSize 是子块的目标长度上限。
	ChildSize int
	// Overlap 是相邻子块之间重叠的字符数下限。实际按句子边界对齐，只会多不会少。
	Overlap int
}

// DefaultSplitOptions 返回规格默认值：父块 2000、子块 300、重叠 50。
func DefaultSplitOptions() SplitOptions {
	return SplitOptions{ParentSize: 2000, ChildSize: 300, Overlap: 50}
}

// ErrBadOptions 表示分块参数不合法。
var ErrBadOptions = fmt.Errorf("分块参数无效")

// validate 检查参数。
func (o SplitOptions) validate() error {
	switch {
	case o.ParentSize <= 0 || o.ChildSize <= 0:
		return fmt.Errorf("%w：父块长度 %d 与子块长度 %d 都必须大于 0", ErrBadOptions, o.ParentSize, o.ChildSize)
	case o.ChildSize > o.ParentSize:
		return fmt.Errorf("%w：子块长度 %d 不能大于父块长度 %d", ErrBadOptions, o.ChildSize, o.ParentSize)
	case o.Overlap < 0 || o.Overlap >= o.ChildSize:
		return fmt.Errorf("%w：重叠 %d 必须小于子块长度 %d", ErrBadOptions, o.Overlap, o.ChildSize)
	}
	return nil
}

// ChildChunk 是父块内的一个子块。偏移相对整篇文档正文，左闭右开。
type ChildChunk struct {
	Seq       int
	StartRune int
	EndRune   int
	Content   string
}

// ParentChunk 是文档的一个父块及其子块。偏移相对整篇文档正文，左闭右开。
type ParentChunk struct {
	Seq       int
	StartRune int
	EndRune   int
	Content   string
	Children  []ChildChunk
}

// Split 把正文切成父块与子块。
//
//   - 全部父块按序拼接等于原文（不丢字、不重复）：切分点只落在段落、行或固定长度上，内容直接取原文切片。
//   - 父块优先在段落边界（空行）上切，过长的段落退到行边界，再过长才按固定长度硬切。
//   - 子块落在所属父块内部，优先在句子边界上切，相邻子块之间至少重叠 Overlap 个字符；只含空白的子块被丢弃。
//   - 空正文返回 nil。
func Split(text string, opt SplitOptions) ([]ParentChunk, error) {
	if err := opt.validate(); err != nil {
		return nil, err
	}
	r := []rune(text)
	if len(r) == 0 {
		return nil, nil
	}
	ranges := parentRanges(r, opt.ParentSize)
	parents := make([]ParentChunk, 0, len(ranges))
	for _, seg := range ranges {
		p := ParentChunk{Seq: len(parents), StartRune: seg[0], EndRune: seg[1], Content: string(r[seg[0]:seg[1]])}
		p.Children = childChunks(r, seg[0], seg[1], opt)
		parents = append(parents, p)
	}
	return parents, nil
}

// span 是正文里的一段左闭右开区间。
type span [2]int

// parentRanges 把正文切成互不重叠、首尾相接的父块区间，每块不超过 size 个字符。
func parentRanges(r []rune, size int) []span {
	out := make([]span, 0, len(r)/size+1)
	// appendSeg 贪心地把一段并入上一个父块；放不下时另起一块。
	appendSeg := func(s, e int) {
		if k := len(out) - 1; k >= 0 && e-out[k][0] <= size {
			out[k][1] = e
			return
		}
		out = append(out, span{s, e})
	}
	paras := paragraphRanges(r)
	for i, para := range paras {
		// 标题边界优先（FR-239）：如果当前段是 Markdown 标题，且把它塞进上一父块后连同紧跟的正文段
		// 会超出 size，就在标题前切开另起父块，避免标题孤立在上一父块末尾而与正文割裂。
		if len(out) > 0 && isHeadingParagraph(r, para) && para[1]-para[0] <= size {
			curStart := out[len(out)-1][0]
			if i+1 < len(paras) && paras[i+1][1]-curStart > size {
				out = append(out, para)
				continue
			}
		}
		if para[1]-para[0] <= size {
			appendSeg(para[0], para[1])
			continue
		}
		// 过长的段落：按行切；单行仍超过 size 的按固定长度硬切。
		for _, line := range lineRanges(r, para[0], para[1]) {
			if line[1]-line[0] <= size {
				appendSeg(line[0], line[1])
				continue
			}
			for s := line[0]; s < line[1]; s += size {
				e := min(s+size, line[1])
				out = append(out, span{s, e})
			}
		}
	}
	return out
}

// isHeadingParagraph 判断一个段落是否以 Markdown 标题（1~6 个 '#' 后跟空白）开头。
func isHeadingParagraph(r []rune, para span) bool {
	i := para[0]
	for i < para[1] && (r[i] == ' ' || r[i] == '\t') {
		i++
	}
	hashes := 0
	for i < para[1] && r[i] == '#' && hashes < 7 {
		hashes++
		i++
	}
	return hashes >= 1 && hashes <= 6 && i < para[1] && (r[i] == ' ' || r[i] == '\t')
}

// paragraphRanges 按空行把正文切成段落。段落末尾的连续空行归属前一段落，开头与末尾的空行也各有归属，
// 因此全部段落首尾相接正好覆盖整篇正文。
func paragraphRanges(r []rune) []span {
	lines := lineRanges(r, 0, len(r))
	var out []span
	for i := 0; i < len(lines); {
		start, end := lines[i][0], lines[i][1]
		i++
		for i < len(lines) && !isBlankLine(r, lines[i]) {
			end = lines[i][1]
			i++
		}
		for i < len(lines) && isBlankLine(r, lines[i]) {
			end = lines[i][1]
			i++
		}
		out = append(out, span{start, end})
	}
	return out
}

// lineRanges 把 [from, to) 切成行，换行符归属它结束的那一行；末行可以没有换行符。
func lineRanges(r []rune, from, to int) []span {
	out := make([]span, 0, (to-from)/80+1)
	s := from
	for i := from; i < to; i++ {
		if r[i] == '\n' {
			out = append(out, span{s, i + 1})
			s = i + 1
		}
	}
	if s < to {
		out = append(out, span{s, to})
	}
	return out
}

func isBlankLine(r []rune, line span) bool {
	for i := line[0]; i < line[1]; i++ {
		if !unicode.IsSpace(r[i]) {
			return false
		}
	}
	return true
}

// childChunks 在父块 [ps, pe) 内切出子块。
func childChunks(r []rune, ps, pe int, opt SplitOptions) []ChildChunk {
	sents := sentenceRanges(r, ps, pe)
	sents = splitLong(r, sents, opt.ChildSize)
	var out []ChildChunk
	i := 0
	for i < len(sents) {
		start, end := sents[i][0], sents[i][1]
		j := i + 1
		for j < len(sents) && sents[j][1]-start <= opt.ChildSize {
			end = sents[j][1]
			j++
		}
		// 末尾的碎片不值得单独嵌入：并入上一个子块，让最后一块覆盖到父块末尾。
		if end == pe && len(out) > 0 && end-start < opt.ChildSize/4 {
			last := &out[len(out)-1]
			last.EndRune = end
			last.Content = string(r[last.StartRune:end])
			break
		}
		if strings.TrimSpace(string(r[start:end])) != "" {
			out = append(out, ChildChunk{Seq: len(out), StartRune: start, EndRune: end, Content: string(r[start:end])})
		}
		if end >= pe {
			break
		}
		// 下一个子块的起点回退到句首：从本块最后一句往前累计，取累计长度达到 Overlap 的那一句作为起点。
		// 若本块仅含单句（如无标点长行硬切出的 ChildSize 块），则按字符级回退 end-Overlap。
		if j == i+1 && opt.Overlap > 0 {
			nextStart := max(end-opt.Overlap, start+1)
			// 截掉后续已重叠覆盖的碎片，保持余下区间从 nextStart 起连续切分
			rest := splitLong(r, sentenceRanges(r, nextStart, pe), opt.ChildSize)
			sents = append(sents[:j], rest...)
			i = j
			continue
		}
		next := j
		acc := 0
		for k := j - 1; k > i; k-- {
			acc += sents[k][1] - sents[k][0]
			if acc >= opt.Overlap {
				next = k
				break
			}
		}
		i = max(next, i+1) // 无论重叠多少，每个子块至少带上一句新内容
	}
	return out
}

// sentenceRanges 把 [from, to) 切成句子：换行处断开，句末标点之后断开。
// 英文句点、感叹号、问号与分号只在后面跟空白或到达末尾时才算句末，避免把 v1.2、e.g. 这类写法切开。
func sentenceRanges(r []rune, from, to int) []span {
	out := make([]span, 0, (to-from)/40+1)
	s := from
	for i := from; i < to; i++ {
		c := r[i]
		if c == '\n' {
			out = append(out, span{s, i + 1})
			s = i + 1
			continue
		}
		if !isSentenceEnd(c) {
			continue
		}
		if isASCIIEnd(c) && i+1 < to && !unicode.IsSpace(r[i+1]) {
			continue
		}
		out = append(out, span{s, i + 1})
		s = i + 1
	}
	if s < to {
		out = append(out, span{s, to})
	}
	return out
}

func isSentenceEnd(c rune) bool {
	switch c {
	case '。', '！', '？', '；', '…', '.', '!', '?', ';':
		return true
	}
	return false
}

func isASCIIEnd(c rune) bool { return c == '.' || c == '!' || c == '?' || c == ';' }

// splitLong 把超过 size 的句子按固定长度硬切。
func splitLong(r []rune, sents []span, size int) []span {
	out := sents[:0:0]
	for _, s := range sents {
		if s[1]-s[0] <= size {
			out = append(out, s)
			continue
		}
		for start := s[0]; start < s[1]; start += size {
			out = append(out, span{start, min(start+size, s[1])})
		}
	}
	return out
}
