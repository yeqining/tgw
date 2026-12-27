package ragvec

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"unsafe"

	"github.com/blevesearch/mmap-go"
)

// 本文件封装向量文件 vectors.bin 的读写、只读内存映射与余弦相似度检索（FR-240、data-model.md 2.5.1 节）。
//
// 并发与平台约束：
//   - 文件按小端 float32 连续存放，第 slot 个向量占 [slot*dim*4, (slot+1)*dim*4) 字节。
//   - Windows 下文件处于映射期间不能截断或删除；写入与 Reset 均在独占锁下先解除映射、改完文件再由读路径按需重映。
//   - 映射期内读取路径只持有读锁，零堆分配直接遍历映射出的 float32 切片（在小端机器上零拷贝）。

// ErrVectorFileMismatch 表示向量文件不存在或长度与元数据（slotCount * dim * 4）不符。
var ErrVectorFileMismatch = errors.New("向量文件缺失或长度不符")

// VectorFile 管理单个 .tgw/rag/vectors.bin 文件。
type VectorFile struct {
	mu        sync.RWMutex
	path      string
	dim       int
	slotCount int
	mapped    mmap.MMap
	floats    []float32 // 指向 mapped（小端主机）或按小端解码的只读视图
}

// OpenVectorFile 创建一个向量文件管理器；不会主动创建或映射文件，直到首次读写。
func OpenVectorFile(path string, dim, slotCount int) *VectorFile {
	return &VectorFile{path: path, dim: dim, slotCount: slotCount}
}

// Path 返回向量文件的路径。
func (v *VectorFile) Path() string { return v.path }

// Configure 更新期望的维度与槽位数；若与当前映射不符则解除旧映射，下次检索按新元数据重映。
func (v *VectorFile) Configure(dim, slotCount int) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.dim == dim && v.slotCount == slotCount {
		return nil
	}
	err := v.unmapLocked()
	v.dim = dim
	v.slotCount = slotCount
	return err
}

// Close 解除映射并释放句柄。
func (v *VectorFile) Close() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.unmapLocked()
}

func (v *VectorFile) unmapLocked() error {
	if v.mapped == nil {
		v.floats = nil
		return nil
	}
	v.floats = nil
	return v.mapped.Unmap()
}

// FileInfo 返回向量文件的当前字节数与健康状态（与 dim * slotCount * 4 校验）。
// slotCount == 0 时文件不存在或 0 字节均视为正常。
func (v *VectorFile) FileInfo(dim, slotCount int) (bytes int64, ok bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	expected := int64(slotCount) * int64(dim) * 4
	fi, err := os.Stat(v.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && expected == 0 {
			return 0, true
		}
		return 0, false
	}
	if fi.IsDir() {
		return 0, false
	}
	return fi.Size(), fi.Size() == expected
}

// Reset 解除映射并删除（或清空）向量文件，供模型切换或文件损坏重建前调用。
func (v *VectorFile) Reset() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.unmapLocked(); err != nil {
		return err
	}
	v.dim = 0
	v.slotCount = 0
	if err := os.Remove(v.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// WriteSlots 把向量按槽位写入 vectors.bin：支持复用旧槽位与末尾追加。
// 向量按 L2 归一化后存盘（零向量原样写入），后续检索只需点积即可得到精确余弦相似度。
// 写入期间会先解除旧映射再写入，并更新新的总槽位数 newSlotCount。
func (v *VectorFile) WriteSlots(dim int, slots []int, vecs [][]float32, newSlotCount int) error {
	if dim <= 0 {
		return fmt.Errorf("向量维度必须大于 0，得到 %d", dim)
	}
	if len(slots) != len(vecs) {
		return fmt.Errorf("槽位数量（%d）与向量数量（%d）不一致", len(slots), len(vecs))
	}
	for i, vec := range vecs {
		if len(vec) != dim {
			return fmt.Errorf("第 %d 个向量长度 %d 与维度 %d 不符", i, len(vec), dim)
		}
		if slots[i] < 0 || slots[i] >= newSlotCount {
			return fmt.Errorf("第 %d 个槽位 %d 越界（总槽位数 %d）", i, slots[i], newSlotCount)
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.unmapLocked(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(v.path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(v.path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()

	stride := int64(dim) * 4
	buf := make([]byte, stride)
	normed := make([]float32, dim)
	for i, vec := range vecs {
		copy(normed, vec)
		normalizeInPlace(normed)
		encodeFloat32LE(buf, normed)
		if _, err := f.WriteAt(buf, int64(slots[i])*stride); err != nil {
			return fmt.Errorf("写入槽位 %d 失败：%w", slots[i], err)
		}
	}
	expectedSize := int64(newSlotCount) * stride
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if fi.Size() < expectedSize {
		// 末尾若有未写满的槽位，用零字节补齐到期望长度。
		if _, err := f.WriteAt([]byte{0}, expectedSize-1); err != nil {
			return err
		}
	}
	if err := f.Sync(); err != nil {
		return err
	}
	v.dim = dim
	v.slotCount = newSlotCount
	return nil
}

// ZeroSlots 原地清零已失效槽位而不缩短文件（遵守 Windows 映射安全与删除文档规则）。
func (v *VectorFile) ZeroSlots(dim int, slots []int) error {
	if len(slots) == 0 || dim <= 0 {
		return nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.unmapLocked(); err != nil {
		return err
	}
	f, err := os.OpenFile(v.path, os.O_RDWR, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	stride := int64(dim) * 4
	zeros := make([]byte, stride)
	for _, slot := range slots {
		if slot < 0 {
			continue
		}
		off := int64(slot) * stride
		if off+stride > fi.Size() {
			continue
		}
		if _, err := f.WriteAt(zeros, off); err != nil {
			return fmt.Errorf("清零槽位 %d 失败：%w", slot, err)
		}
	}
	return nil
}

// Compact 把仍有效的槽位紧凑重写到新文件并原子替换，返回旧槽位到新槽位的映射表。
// 应在解除映射且没有并发读写时调用（如启动阶段或后台整理）。
func (v *VectorFile) Compact(dim int, validSlots []int) (oldToNew map[int]int, err error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.unmapLocked(); err != nil {
		return nil, err
	}
	oldToNew = make(map[int]int, len(validSlots))
	if len(validSlots) == 0 {
		if rmErr := os.Remove(v.path); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return nil, rmErr
		}
		v.dim = dim
		v.slotCount = 0
		return oldToNew, nil
	}
	sorted := append([]int(nil), validSlots...)
	sort.Ints(sorted)
	src, err := os.Open(v.path)
	if err != nil {
		return nil, err
	}
	tmpPath := v.path + ".compact"
	dst, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
	if err != nil {
		src.Close()
		return nil, err
	}
	stride := int64(dim) * 4
	buf := make([]byte, stride)
	for newSlot, oldSlot := range sorted {
		if _, err := src.ReadAt(buf, int64(oldSlot)*stride); err != nil {
			src.Close()
			dst.Close()
			_ = os.Remove(tmpPath)
			return nil, fmt.Errorf("读取槽位 %d 失败：%w", oldSlot, err)
		}
		if _, err := dst.Write(buf); err != nil {
			src.Close()
			dst.Close()
			_ = os.Remove(tmpPath)
			return nil, err
		}
		oldToNew[oldSlot] = newSlot
	}
	if err := dst.Sync(); err != nil {
		src.Close()
		dst.Close()
		_ = os.Remove(tmpPath)
		return nil, err
	}
	src.Close()
	dst.Close()
	if err := os.Rename(tmpPath, v.path); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	v.dim = dim
	v.slotCount = len(sorted)
	return oldToNew, nil
}

// 映射前在同一个文件句柄上核对长度。映射的释放由 unmapLocked 负责。
func mapFileReadOnly(path string, expectedSize int64) (mmap.MMap, error) {
	if expectedSize <= 0 || int64(int(expectedSize)) != expectedSize {
		return nil, fmt.Errorf("向量文件映射长度无效：%d", expectedSize)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() != expectedSize {
		return nil, fmt.Errorf("向量文件长度不符：实际 %d 字节，期望 %d 字节", info.Size(), expectedSize)
	}
	return mmap.MapRegion(f, int(expectedSize), mmap.RDONLY, 0, 0)
}

// lockMapped 确保向量文件按 (dim, slotCount) 映射进只读内存，并在持有锁（快路径为读锁，冷启动映射时为写锁）的状态下返回解锁函数。
// 这样映射建立与使用之间没有空档，并发写操作不会在空档里解除刚建好的映射。
func (v *VectorFile) lockMapped(dim, slotCount int) (unlock func(), err error) {
	expected := int64(slotCount) * int64(dim) * 4
	v.mu.RLock()
	if v.mapped != nil && v.dim == dim && v.slotCount == slotCount && int64(len(v.mapped)) == expected {
		return v.mu.RUnlock, nil
	}
	v.mu.RUnlock()

	v.mu.Lock()
	if v.mapped != nil && v.dim == dim && v.slotCount == slotCount && int64(len(v.mapped)) == expected {
		return v.mu.Unlock, nil
	}
	if err := v.unmapLocked(); err != nil {
		v.mu.Unlock()
		return nil, err
	}
	m, err := mapFileReadOnly(v.path, expected)
	if err != nil {
		v.mu.Unlock()
		return nil, fmt.Errorf("%w：%v", ErrVectorFileMismatch, err)
	}
	v.mapped = m
	v.dim = dim
	v.slotCount = slotCount
	v.floats = bytesAsFloat32LE(m)
	return v.mu.Unlock, nil
}

// ScoredSlot 是一次语义检索的候选槽位与余弦相似度分数。
type ScoredSlot struct {
	Slot  int
	Score float32
}

// SearchTopK 在已映射的向量文件中，对给定的有效槽位列表计算与 query 的余弦相似度并返回前 k 项（降序）。
// 仅在热路径读取映射出的连续 float32 切片，单次遍历零堆分配。
// query 会在内部拷贝并 L2 归一化；零向量查询直接返回 nil。
func (v *VectorFile) SearchTopK(dim, slotCount int, query []float32, validSlots []int, k int) ([]ScoredSlot, error) {
	if k <= 0 || len(validSlots) == 0 || slotCount == 0 {
		return nil, nil
	}
	if len(query) != dim {
		return nil, fmt.Errorf("查询向量长度 %d 与索引维度 %d 不符", len(query), dim)
	}
	qNorm := make([]float32, dim)
	copy(qNorm, query)
	if normalizeInPlace(qNorm) == 0 {
		return nil, nil
	}
	unlock, err := v.lockMapped(dim, slotCount)
	if err != nil {
		return nil, err
	}
	defer unlock()

	floats := v.floats
	totalFloats := len(floats)
	limit := min(k, len(validSlots))
	top := make([]ScoredSlot, 0, limit+1)
	var minScore float32 = -2.0
	for _, slot := range validSlots {
		if slot < 0 || slot >= slotCount {
			continue
		}
		off := slot * dim
		if off+dim > totalFloats {
			continue
		}
		score := dotProduct(qNorm, floats[off:off+dim])
		if len(top) < limit || score > minScore {
			top = insertTopK(top, ScoredSlot{Slot: slot, Score: score}, limit)
			minScore = top[len(top)-1].Score
		}
	}
	return top, nil
}

// ReadSlot 读取单个槽位的归一化向量（供测试与调试校验）。
func (v *VectorFile) ReadSlot(dim, slotCount, slot int) ([]float32, error) {
	if slot < 0 || slot >= slotCount {
		return nil, fmt.Errorf("槽位 %d 越界（总槽位数 %d）", slot, slotCount)
	}
	unlock, err := v.lockMapped(dim, slotCount)
	if err != nil {
		return nil, err
	}
	defer unlock()
	off := slot * dim
	out := make([]float32, dim)
	copy(out, v.floats[off:off+dim])
	return out, nil
}

func insertTopK(top []ScoredSlot, item ScoredSlot, k int) []ScoredSlot {
	// 按分数降序、同分按 slot 升序保持确定性。
	idx := len(top)
	for idx > 0 {
		prev := top[idx-1]
		if item.Score < prev.Score || (item.Score == prev.Score && item.Slot > prev.Slot) {
			break
		}
		idx--
	}
	if idx >= k {
		return top
	}
	if len(top) < k {
		top = append(top, ScoredSlot{})
	}
	copy(top[idx+1:], top[idx:len(top)-1])
	top[idx] = item
	return top
}

// CosineSimilarity 计算两个等长向量的余弦相似度；任一向量为零向量或长度不等时返回 0。
func CosineSimilarity(a, b []float32) float32 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		fa, fb := float64(a[i]), float64(b[i])
		dot += fa * fb
		na += fa * fa
		nb += fb * fb
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return float32(dot / (math.Sqrt(na) * math.Sqrt(nb)))
}

// normalizeInPlace 原地 L2 归一化并返回原模长。
func normalizeInPlace(v []float32) float64 {
	var sum float64
	for _, x := range v {
		fx := float64(x)
		sum += fx * fx
	}
	if sum == 0 {
		return 0
	}
	norm := math.Sqrt(sum)
	inv := float32(1.0 / norm)
	for i := range v {
		v[i] *= inv
	}
	return norm
}

// dotProduct 用 4 路展开计算点积，兼顾精度与吞吐。
func dotProduct(a, b []float32) float32 {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	var s0, s1, s2, s3 float32
	i := 0
	for ; i+3 < n; i += 4 {
		s0 += a[i] * b[i]
		s1 += a[i+1] * b[i+1]
		s2 += a[i+2] * b[i+2]
		s3 += a[i+3] * b[i+3]
	}
	sum := (s0 + s1) + (s2 + s3)
	for ; i < n; i++ {
		sum += a[i] * b[i]
	}
	return sum
}

func encodeFloat32LE(dst []byte, src []float32) {
	for i, x := range src {
		binary.LittleEndian.PutUint32(dst[i*4:], math.Float32bits(x))
	}
}

// isLittleEndian 在启动时探测主机字节序。
var isLittleEndian = func() bool {
	var x uint16 = 0x0102
	return *(*byte)(unsafe.Pointer(&x)) == 0x02
}()

// bytesAsFloat32LE 在小端主机上零拷贝把映射页视为 []float32；大端主机回退解码一份切片。
func bytesAsFloat32LE(b []byte) []float32 {
	n := len(b) / 4
	if n == 0 {
		return nil
	}
	if isLittleEndian {
		return unsafe.Slice((*float32)(unsafe.Pointer(&b[0])), n)
	}
	out := make([]float32, n)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return out
}

// AllocateSlots 为 count 个新向量分配槽位：优先复用 reusableSlots（已失效槽位，按升序），
// 不够时从 currentSlotCount 起顺延追加。返回分配到的槽位列表与新的总槽位数。
func AllocateSlots(reusableSlots []int, currentSlotCount, count int) (assigned []int, newSlotCount int) {
	if count <= 0 {
		return nil, currentSlotCount
	}
	reuse := append([]int(nil), reusableSlots...)
	sort.Ints(reuse)
	assigned = make([]int, 0, count)
	for _, s := range reuse {
		if s >= 0 && s < currentSlotCount {
			assigned = append(assigned, s)
			if len(assigned) == count {
				return assigned, currentSlotCount
			}
		}
	}
	next := currentSlotCount
	for len(assigned) < count {
		assigned = append(assigned, next)
		next++
	}
	return assigned, next
}
