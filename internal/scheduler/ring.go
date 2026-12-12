package scheduler

import (
	"strings"
	"sync"
)

// ring 是输出末尾的环形缓冲：只保留最后 n 行（FR-139，默认 2000 行，约 200 KB 以内）。
// 「读输出的 goroutine」写、「循环 goroutine」读，所以加锁。
type ring struct {
	mu    sync.Mutex
	lines []string
	// head 是最旧一行所在的下标；写满后绕回。
	head  int
	count int
	n     int
}

// newRing 创建保留 n 行的缓冲。
func newRing(n int) *ring {
	if n <= 0 {
		n = DefaultTailLines
	}
	return &ring{lines: make([]string, n), n: n}
}

// Add 追加一行。超过容量时覆盖最旧的一行。
func (r *ring) Add(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	pos := (r.head + r.count) % r.n
	r.lines[pos] = line
	if r.count < r.n {
		r.count++
	} else {
		r.head = (r.head + 1) % r.n
	}
}

// Lines 返回缓冲里的行，按从旧到新。
func (r *ring) Lines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, r.count)
	for i := 0; i < r.count; i++ {
		out[i] = r.lines[(r.head+i)%r.n]
	}
	return out
}

// String 返回缓冲里的全部行，以换行连接（末尾不带换行）。
func (r *ring) String() string { return strings.Join(r.Lines(), "\n") }

// Len 返回当前行数。
func (r *ring) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.count
}
