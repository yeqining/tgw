package scheduler

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

// TestRingKeepsLastN 覆盖 FR-139：输出环形缓冲只保留最后 n 行，按从旧到新返回。
func TestRingKeepsLastN(t *testing.T) {
	r := newRing(3)
	if r.Len() != 0 || len(r.Lines()) != 0 {
		t.Fatalf("空缓冲不应有行：Len=%d Lines=%v", r.Len(), r.Lines())
	}
	for i := 1; i <= 5; i++ {
		r.Add(fmt.Sprintf("l%d", i))
	}
	if got, want := strings.Join(r.Lines(), ","), "l3,l4,l5"; got != want {
		t.Errorf("应只保留最后 3 行：得到 %q，应为 %q", got, want)
	}
	if r.Len() != 3 {
		t.Errorf("写满后行数应停在容量：Len=%d", r.Len())
	}
	if got := r.String(); got != "l3\nl4\nl5" {
		t.Errorf("String 应以换行连接、末尾不带换行：得到 %q", got)
	}
}

// TestRingDefaultIs2000 覆盖默认容量：newRing(0) 或负数都用 DefaultTailLines。
// 执行记录的输出末尾最多 2000 行（contracts/dashboard-api.md 的 tailLines 上限）靠的是这个数。
func TestRingDefaultIs2000(t *testing.T) {
	if DefaultTailLines != 2000 {
		t.Fatalf("FR-139 的默认行数应为 2000，得到 %d", DefaultTailLines)
	}
	for _, n := range []int{0, -1} {
		r := newRing(n)
		for i := 0; i < DefaultTailLines+25; i++ {
			r.Add(fmt.Sprintf("x%d", i))
		}
		if r.Len() != DefaultTailLines {
			t.Errorf("newRing(%d) 的容量应为 %d：Len=%d", n, DefaultTailLines, r.Len())
		}
		lines := r.Lines()
		if first, last := lines[0], lines[len(lines)-1]; first != "x25" || last != fmt.Sprintf("x%d", DefaultTailLines+24) {
			t.Errorf("newRing(%d) 应丢掉最旧的 25 行：首行 %q，末行 %q", n, first, last)
		}
	}
}

// TestRingConcurrent 覆盖并发安全：写的一方（读输出的 goroutine）与读的一方（循环 goroutine）
// 同时使用不丢数据、不越界。
func TestRingConcurrent(t *testing.T) {
	r := newRing(16)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 2000; i++ {
			r.Add(fmt.Sprintf("w%d", i))
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 2000; i++ {
			if lines := r.Lines(); len(lines) > 16 {
				t.Errorf("行数超过容量：%d", len(lines))
				return
			}
			_ = r.String()
		}
	}()
	wg.Wait()
	if last := r.Lines(); last[len(last)-1] != "w1999" {
		t.Errorf("末行应是最后写入的一行：得到 %q", last[len(last)-1])
	}
}
