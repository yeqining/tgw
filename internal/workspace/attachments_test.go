package workspace

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAttachmentsAndProjectDirs 验证项目目录初始化、附件落盘到 .tmp/<uuid>/attachments/、
// 大小上限、路径穿越防护、删除与 .tmp 动态切换（FR-223、FR-232）。
func TestAttachmentsAndProjectDirs(t *testing.T) {
	base := t.TempDir()
	l, err := ResolveWithBase(base, "")
	if err != nil {
		t.Fatal(err)
	}
	uuid := "11111111-2222-4333-8444-555555555555"
	if err := InitProjectDirs(l, uuid); err != nil {
		t.Fatalf("InitProjectDirs 失败：%v", err)
	}
	for _, d := range []string{
		filepath.Join(l.MemoryDir, uuid),
		filepath.Join(l.RAGDir, uuid),
		filepath.Join(l.CurrentTmpDir(), uuid, "attachments"),
		filepath.Join(l.CurrentTmpDir(), uuid, "runs"),
	} {
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			t.Errorf("项目目录 %s 未创建：%v", d, err)
		}
	}

	// 正常落盘（带项目）
	payload := []byte("fake-png-bytes-1234567890")
	rel, size, err := SaveAttachment(l, uuid, "design screenshot.png", bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("SaveAttachment 失败：%v", err)
	}
	if size != int64(len(payload)) {
		t.Errorf("size = %d, want %d", size, len(payload))
	}
	if !strings.HasPrefix(rel, uuid+"/attachments/") || !strings.HasSuffix(rel, "design screenshot.png") {
		t.Errorf("relPath = %q，应落在 <uuid>/attachments/ 下", rel)
	}
	abs, err := AttachmentAbsPath(l, rel)
	if err != nil {
		t.Fatalf("AttachmentAbsPath 失败：%v", err)
	}
	if !AttachmentExists(l, rel) {
		t.Errorf("附件应存在于磁盘：%s", abs)
	}
	got, err := os.ReadFile(abs)
	if err != nil || !bytes.Equal(got, payload) {
		t.Errorf("落盘内容不一致：got=%q err=%v", got, err)
	}

	// 无项目（uuid=""）落在 _unassigned/attachments/
	relU, _, err := SaveAttachment(l, "", "notes.pdf", strings.NewReader("pdf-data"))
	if err != nil {
		t.Fatalf("无项目 SaveAttachment 失败：%v", err)
	}
	if !strings.HasPrefix(relU, Unassigned+"/attachments/") {
		t.Errorf("无项目 relPath = %q", relU)
	}

	// 路径穿越拒绝
	if _, err := AttachmentAbsPath(l, "../escape.bin"); !errors.Is(err, ErrOutsideRoot) {
		t.Errorf("路径穿越应返回 ErrOutsideRoot，got=%v", err)
	}
	if err := DeleteAttachmentFile(l, "../escape.bin"); !errors.Is(err, ErrOutsideRoot) {
		t.Errorf("删除路径穿越应返回 ErrOutsideRoot，got=%v", err)
	}

	// 删除附件
	if err := DeleteAttachmentFile(l, rel); err != nil {
		t.Fatalf("DeleteAttachmentFile 失败：%v", err)
	}
	if AttachmentExists(l, rel) {
		t.Errorf("删除后文件不应再存在")
	}

	// 超过大小上限：使用 saveAttachmentLimited 避免测试分配 50MB 内存
	if _, _, err := saveAttachmentLimited(l, uuid, "big.bin", io.LimitReader(zeroReader{}, 1025), 1024); !errors.Is(err, ErrTooLarge) {
		t.Errorf("超限应返回 ErrTooLarge，got=%v", err)
	}

	// 动态切换 .tmp（FR-223）：立即可用于新附件与目录查询
	newTmp := filepath.Join(t.TempDir(), "custom-tmp")
	if err := l.SetTmpDir(newTmp); err != nil {
		t.Fatalf("SetTmpDir 失败：%v", err)
	}
	if l.CurrentTmpDir() != newTmp {
		t.Errorf("CurrentTmpDir = %q, want %q", l.CurrentTmpDir(), newTmp)
	}
	rel2, _, err := SaveAttachment(l, uuid, "after-move.png", strings.NewReader("img"))
	if err != nil {
		t.Fatalf("切换 .tmp 后 SaveAttachment 失败：%v", err)
	}
	abs2, err := AttachmentAbsPath(l, rel2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(strings.ToLower(filepath.ToSlash(abs2)), strings.ToLower(filepath.ToSlash(newTmp))+"/") {
		t.Errorf("新附件应落在新 .tmp 下：%s", abs2)
	}
}

// TestListTaskMemoryInfos 验证记忆文件清单带大小与修改时间，且返回目录路径。
func TestListTaskMemoryInfos(t *testing.T) {
	l, err := ResolveWithBase(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	uuid := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	if err := ArchiveTask(l, uuid, ArchiveInput{TaskID: 2, Title: "任务二", State: "done", UserPrompt: "二"}); err != nil {
		t.Fatal(err)
	}
	if err := ArchiveTask(l, uuid, ArchiveInput{TaskID: 10, Title: "任务十", State: "done", UserPrompt: "十"}); err != nil {
		t.Fatal(err)
	}
	dir, err := ProjectMemoryDir(l, uuid)
	if err != nil || dir != filepath.Join(l.MemoryDir, uuid) {
		t.Fatalf("ProjectMemoryDir = %q err=%v", dir, err)
	}
	infos, err := ListTaskMemoryInfos(l, uuid)
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != 2 || infos[0].Name != "task-10.md" || infos[1].Name != "task-2.md" {
		t.Fatalf("记忆文件应按任务号倒序排列：%+v", infos)
	}
	if infos[0].SizeBytes <= 0 || infos[0].UpdatedAt <= 0 {
		t.Errorf("应包含文件大小与修改时间：%+v", infos[0])
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}
