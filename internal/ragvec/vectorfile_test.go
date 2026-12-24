package ragvec

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func closeQuiet(vf *VectorFile) { _ = vf.Close() }

func TestCosineSimilarityAndAllocateSlots(t *testing.T) {
	if got := CosineSimilarity([]float32{1, 0}, []float32{1, 0}); math.Abs(float64(got-1)) > 1e-6 {
		t.Fatalf("同向余弦应为 1，得到 %v", got)
	}
	if got := CosineSimilarity([]float32{1, 0}, []float32{0, 1}); math.Abs(float64(got)) > 1e-6 {
		t.Fatalf("正交余弦应为 0，得到 %v", got)
	}
	if got := CosineSimilarity([]float32{1, 0}, []float32{-1, 0}); math.Abs(float64(got+1)) > 1e-6 {
		t.Fatalf("反向余弦应为 -1，得到 %v", got)
	}
	if got := CosineSimilarity([]float32{0, 0}, []float32{1, 1}); got != 0 {
		t.Fatalf("零向量余弦应为 0，得到 %v", got)
	}
	if got := CosineSimilarity([]float32{1}, []float32{1, 2}); got != 0 {
		t.Fatalf("长度不等余弦应为 0，得到 %v", got)
	}

	assigned, total := AllocateSlots([]int{5, 3, 9}, 10, 2)
	if total != 10 || fmt.Sprint(assigned) != "[3 5]" {
		t.Fatalf("应优先复用最小失效槽位：%v total=%d", assigned, total)
	}
	assigned, total = AllocateSlots([]int{5, 3}, 10, 4)
	if total != 12 || fmt.Sprint(assigned) != "[3 5 10 11]" {
		t.Fatalf("失效槽位不够时应顺延追加：%v total=%d", assigned, total)
	}
	assigned, total = AllocateSlots(nil, 7, 0)
	if total != 7 || assigned != nil {
		t.Fatalf("count=0 不应分配：%v total=%d", assigned, total)
	}
}

// TestVectorFileWriteSearchReuseCompact 覆盖向量文件的写入、校验、检索、清零、槽位复用与压缩（FR-240）。
func TestVectorFileWriteSearchReuseCompact(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "vectors.bin")
	vf := OpenVectorFile(path, 4, 0)
	t.Cleanup(func() { closeQuiet(vf) })

	// 还没有向量：slotCount = 0 时文件不存在属于正常；期望有槽位而文件缺失则不健康。
	if _, ok := vf.FileInfo(4, 0); !ok {
		t.Fatal("空索引的向量文件应视为正常")
	}
	if _, ok := vf.FileInfo(4, 3); ok {
		t.Fatal("期望 3 个槽位而文件不存在时不应视为正常")
	}

	vecs := [][]float32{{1, 0, 0, 0}, {0, 1, 0, 0}, {1, 1, 0, 0}}
	if err := vf.WriteSlots(4, []int{0, 1, 2}, vecs, 3); err != nil {
		t.Fatalf("写入向量失败：%v", err)
	}
	if size, ok := vf.FileInfo(4, 3); !ok || size != 3*4*4 {
		t.Fatalf("写入后文件长度应等于 槽位数 × 维度 × 4：size=%d ok=%v", size, ok)
	}
	if _, ok := vf.FileInfo(4, 4); ok {
		t.Fatal("槽位数与文件长度不符时不应视为正常")
	}
	// 文件内容是归一化后的小端 float32：第 2 个向量 (1,1,0,0) 存成 (1/√2, 1/√2, 0, 0)。
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 48 {
		t.Fatalf("文件应为 48 字节，得到 %d", len(raw))
	}
	if got := math.Float32frombits(binary.LittleEndian.Uint32(raw[8*4:])); math.Abs(float64(got-1/math.Sqrt2)) > 1e-6 {
		t.Fatalf("向量应归一化后存盘，得到 %v", got)
	}

	// 参数校验
	if err := vf.WriteSlots(0, []int{0}, [][]float32{{1}}, 1); err == nil {
		t.Error("维度为 0 应报错")
	}
	if err := vf.WriteSlots(4, []int{0, 1}, [][]float32{{1, 0, 0, 0}}, 2); err == nil {
		t.Error("槽位数与向量数不一致应报错")
	}
	if err := vf.WriteSlots(4, []int{0}, [][]float32{{1, 2, 3}}, 1); err == nil {
		t.Error("向量长度与维度不符应报错")
	}
	if err := vf.WriteSlots(4, []int{5}, [][]float32{{1, 0, 0, 0}}, 2); err == nil {
		t.Error("槽位越界应报错")
	}

	// 检索：查询向量与槽位 0 最接近，其次是槽位 2，最后是槽位 1。
	q := []float32{1, 0.1, 0, 0}
	top, err := vf.SearchTopK(4, 3, q, []int{0, 1, 2}, 2)
	if err != nil {
		t.Fatalf("检索失败：%v", err)
	}
	if len(top) != 2 || top[0].Slot != 0 || top[1].Slot != 2 {
		t.Fatalf("检索结果不对：%+v", top)
	}
	for _, item := range []struct {
		got  ScoredSlot
		want []float32
	}{{top[0], vecs[0]}, {top[1], vecs[2]}} {
		want := CosineSimilarity(q, item.want)
		if math.Abs(float64(item.got.Score-want)) > 1e-5 {
			t.Errorf("槽位 %d 的分数应为 %v，得到 %v", item.got.Slot, want, item.got.Score)
		}
	}
	// 越界与无效槽位被跳过；k 大于候选数时返回全部。
	top, err = vf.SearchTopK(4, 3, q, []int{9, -1, 1}, 10)
	if err != nil || len(top) != 1 || top[0].Slot != 1 {
		t.Fatalf("越界槽位应被跳过：%+v err=%v", top, err)
	}
	if top, err := vf.SearchTopK(4, 3, []float32{0, 0, 0, 0}, []int{0}, 1); err != nil || top != nil {
		t.Fatalf("零向量查询应返回 nil：%+v err=%v", top, err)
	}
	if _, err := vf.SearchTopK(4, 3, []float32{1, 2}, []int{0}, 1); err == nil {
		t.Fatal("查询向量维度不符应报错")
	}

	// 清零槽位 1（删除文档时不缩短文件，只原地清零）。
	if err := vf.ZeroSlots(4, []int{1, 99, -1}); err != nil {
		t.Fatalf("清零槽位失败：%v", err)
	}
	if size, ok := vf.FileInfo(4, 3); !ok || size != 48 {
		t.Fatalf("清零不应改变文件长度：size=%d ok=%v", size, ok)
	}
	if got, err := vf.ReadSlot(4, 3, 1); err != nil || fmt.Sprint(got) != "[0 0 0 0]" {
		t.Fatalf("清零后应读到全零：%v err=%v", got, err)
	}
	if got, err := vf.ReadSlot(4, 3, 0); err != nil || math.Abs(float64(got[0]-1)) > 1e-6 {
		t.Fatalf("槽位 0 应保持不变：%v err=%v", got, err)
	}
	if _, err := vf.ReadSlot(4, 3, 3); err == nil {
		t.Fatal("读取越界槽位应报错")
	}

	// 复用失效槽位 1 写入新向量，并追加槽位 3。
	if err := vf.WriteSlots(4, []int{1}, [][]float32{{0, 0, 1, 0}}, 3); err != nil {
		t.Fatalf("复用槽位失败：%v", err)
	}
	if got, err := vf.ReadSlot(4, 3, 1); err != nil || fmt.Sprint(got) != "[0 0 1 0]" {
		t.Fatalf("复用槽位后应读到新向量：%v err=%v", got, err)
	}
	if err := vf.WriteSlots(4, []int{3}, [][]float32{{0, 0, 0, 1}}, 4); err != nil {
		t.Fatalf("追加槽位失败：%v", err)
	}
	if size, ok := vf.FileInfo(4, 4); !ok || size != 64 {
		t.Fatalf("追加后文件应为 64 字节：size=%d ok=%v", size, ok)
	}
	top, err = vf.SearchTopK(4, 4, []float32{0, 0, 0, 1}, []int{0, 1, 2, 3}, 1)
	if err != nil || len(top) != 1 || top[0].Slot != 3 || math.Abs(float64(top[0].Score-1)) > 1e-5 {
		t.Fatalf("应命中槽位 3：%+v err=%v", top, err)
	}

	// 压缩：有效槽位 {3, 0} 依升序紧凑为 {0 → 0, 3 → 1}。
	mapping, err := vf.Compact(4, []int{3, 0})
	if err != nil {
		t.Fatalf("压缩失败：%v", err)
	}
	if len(mapping) != 2 || mapping[0] != 0 || mapping[3] != 1 {
		t.Fatalf("压缩映射不对：%v", mapping)
	}
	if size, ok := vf.FileInfo(4, 2); !ok || size != 32 {
		t.Fatalf("压缩后文件应为 32 字节：size=%d ok=%v", size, ok)
	}
	if got, err := vf.ReadSlot(4, 2, 1); err != nil || fmt.Sprint(got) != "[0 0 0 1]" {
		t.Fatalf("压缩后槽位 1 应是原槽位 3 的向量：%v err=%v", got, err)
	}
	// 没有任何有效槽位时文件被移除。
	mapping, err = vf.Compact(4, nil)
	if err != nil || len(mapping) != 0 {
		t.Fatalf("无有效槽位的压缩应返回空映射：%v err=%v", mapping, err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("压缩后文件应已移除：%v", err)
	}
	if _, ok := vf.FileInfo(4, 0); !ok {
		t.Fatal("压缩为空后空索引应视为正常")
	}
}

// TestVectorFileDetectsMismatch 验证文件缺失或长度不符时检索报 ErrVectorFileMismatch，Configure 后按新元数据重映。
func TestVectorFileDetectsMismatch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vectors.bin")
	vf := OpenVectorFile(path, 2, 2)
	t.Cleanup(func() { closeQuiet(vf) })

	if _, err := vf.SearchTopK(2, 2, []float32{1, 0}, []int{0, 1}, 2); !errors.Is(err, ErrVectorFileMismatch) {
		t.Fatalf("文件缺失应报 ErrVectorFileMismatch，得到 %v", err)
	}
	if err := os.WriteFile(path, []byte{1, 2, 3}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := vf.SearchTopK(2, 2, []float32{1, 0}, []int{0, 1}, 2); !errors.Is(err, ErrVectorFileMismatch) {
		t.Fatalf("文件长度不符应报 ErrVectorFileMismatch，得到 %v", err)
	}
	if got, err := vf.SearchTopK(2, 0, []float32{1, 0}, []int{0, 1}, 2); err != nil || len(got) != 0 {
		t.Fatalf("零槽位应直接返回空结果，得到 %v %v", got, err)
	}
	if size, ok := vf.FileInfo(2, 0); ok || size != 3 {
		t.Fatalf("slotCount = 0 但文件非空时应报告不健康：size=%d ok=%v", size, ok)
	}
	if err := vf.Reset(); err != nil {
		t.Fatalf("Reset 失败：%v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Reset 后文件应已移除：%v", err)
	}
	if err := vf.Reset(); err != nil {
		t.Fatalf("重复 Reset 不应报错：%v", err)
	}

	if err := vf.WriteSlots(2, []int{0, 1}, [][]float32{{1, 0}, {0, 1}}, 2); err != nil {
		t.Fatal(err)
	}
	if err := vf.Configure(2, 1); err != nil {
		t.Fatalf("Configure 失败：%v", err)
	}
	if size, ok := vf.FileInfo(2, 1); ok || size != 16 {
		t.Fatalf("按新的槽位数校验应发现长度不符：size=%d ok=%v", size, ok)
	}
	if err := vf.Configure(2, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := vf.SearchTopK(2, 2, []float32{1, 0}, []int{0, 1}, 2); err != nil {
		t.Fatalf("恢复元数据后应能检索：%v", err)
	}
}

// TestVectorFileConcurrentSearchDuringWrite 验证一边检索一边写入时不会读到被解除的映射（配合 -race 运行）。
func TestVectorFileConcurrentSearchDuringWrite(t *testing.T) {
	dir := t.TempDir()
	vf := OpenVectorFile(filepath.Join(dir, "vectors.bin"), 8, 4)
	t.Cleanup(func() { closeQuiet(vf) })
	if err := vf.WriteSlots(8, []int{0, 1, 2, 3}, [][]float32{{1, 0, 0, 0, 0, 0, 0, 0}, {0, 1, 0, 0, 0, 0, 0, 0}, {0, 0, 1, 0, 0, 0, 0, 0}, {0, 0, 0, 1, 0, 0, 0, 0}}, 4); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				top, err := vf.SearchTopK(8, 4, []float32{1, 1, 0, 0, 0, 0, 0, 0}, []int{0, 1, 2, 3}, 2)
				if err != nil {
					t.Errorf("并发检索不应报错：%v", err)
					return
				}
				if len(top) != 2 {
					t.Errorf("并发检索应返回 2 项：%+v", top)
					return
				}
			}
		}()
	}
	for i := 0; i < 40; i++ {
		if err := vf.WriteSlots(8, []int{i % 4}, [][]float32{{1, 0, 0, 0, 0, 0, 0, 0}}, 4); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
}

// TestBytesAsFloat32LEBigEndianFallback 验证大端主机上的解码分支与小端零拷贝分支结果一致。
func TestBytesAsFloat32LEBigEndianFallback(t *testing.T) {
	buf := make([]byte, 12)
	encodeFloat32LE(buf, []float32{1.5, -2, 3.25})
	le := bytesAsFloat32LE(buf)
	saved := isLittleEndian
	isLittleEndian = false
	be := bytesAsFloat32LE(buf)
	isLittleEndian = saved
	if fmt.Sprint(le) != fmt.Sprint(be) || fmt.Sprint(le) != "[1.5 -2 3.25]" {
		t.Fatalf("两种字节序的解码结果应一致：le=%v be=%v", le, be)
	}
	if bytesAsFloat32LE(nil) != nil {
		t.Fatal("空输入应返回 nil")
	}
}

// TestSearchTopKLatencySC213 对应成功标准 SC-213：本机 1 万个子块（1536 维）的一次语义检索（不含嵌入与重排的网络耗时）
// 必须在 100 毫秒内完成。计时前先预热一次让文件完成映射，取 5 次中的最小值以排除调度抖动。
func TestSearchTopKLatencySC213(t *testing.T) {
	const slots, dim = 10000, 1536
	dir := t.TempDir()
	path := filepath.Join(dir, "vectors.bin")
	rng := rand.New(rand.NewSource(20261214))
	raw := make([]byte, slots*dim*4)
	vec := make([]float32, dim)
	for i := 0; i < slots; i++ {
		for j := range vec {
			vec[j] = rng.Float32() - 0.5
		}
		encodeFloat32LE(raw[i*dim*4:(i+1)*dim*4], vec)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	vf := OpenVectorFile(path, dim, slots)
	t.Cleanup(func() { closeQuiet(vf) })
	all := make([]int, slots)
	for i := range all {
		all[i] = i
	}
	q := make([]float32, dim)
	for j := range q {
		q[j] = rng.Float32() - 0.5
	}
	if top, err := vf.SearchTopK(dim, slots, q, all, 20); err != nil || len(top) != 20 {
		t.Fatalf("预热检索失败：len=%d err=%v", len(top), err)
	}
	best := time.Duration(1 << 62)
	for i := 0; i < 5; i++ {
		start := time.Now()
		top, err := vf.SearchTopK(dim, slots, q, all, 20)
		elapsed := time.Since(start)
		if err != nil || len(top) != 20 {
			t.Fatalf("检索失败：len=%d err=%v", len(top), err)
		}
		for j := 1; j < len(top); j++ {
			if top[j-1].Score < top[j].Score {
				t.Fatalf("结果应按分数降序：%v", top)
			}
		}
		if elapsed < best {
			best = elapsed
		}
	}
	t.Logf("SC-213 检索延迟：%d 个子块 × %d 维，单次语义检索最小耗时 %.1f 毫秒（上限 100 毫秒）", slots, dim, float64(best.Microseconds())/1000)
	if best > 100*time.Millisecond {
		t.Fatalf("SC-213：单次语义检索耗时 %.1f 毫秒，超过 100 毫秒上限", float64(best.Microseconds())/1000)
	}
}
