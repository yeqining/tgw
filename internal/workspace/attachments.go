package workspace

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"tgw/internal/model"
)

// 本文件是任务附件的磁盘读写（FR-232）：图片、PDF、日志等大文件落盘到 .tmp/<项目UUID>/attachments/，
// 不进 .tgw/memory，清理 .tmp 后直接释放空间。

// MaxAttachmentBytes 是单个附件的大小上限（50MB，FR-232）。
const MaxAttachmentBytes int64 = 50 << 20

// SaveAttachment 流式把附件写入 .tmp/<uuid>/attachments/（无项目时入 _unassigned），返回相对 .tmp 根的
// 正斜杠路径与实际字节数。超过 MaxAttachmentBytes 时删除临时文件并返回 ErrTooLarge。
func SaveAttachment(l *Layout, projectUUID, fileName string, r io.Reader) (relPath string, size int64, err error) {
	return saveAttachmentLimited(l, projectUUID, fileName, r, MaxAttachmentBytes)
}

func saveAttachmentLimited(l *Layout, projectUUID, fileName string, r io.Reader, limit int64) (string, int64, error) {
	if l == nil {
		return "", 0, errors.New("工作区布局未初始化")
	}
	clean, err := cleanFileName(fileName)
	if err != nil {
		return "", 0, model.Invalid("%s", err.Error())
	}
	uuid := projectUUID
	if uuid == "" {
		uuid = Unassigned
	}
	if err := checkDirName(uuid); err != nil {
		return "", 0, err
	}
	tmpRoot := l.CurrentTmpDir()
	dir := filepath.Join(tmpRoot, uuid, "attachments")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", 0, fmt.Errorf("创建附件目录失败：%w", err)
	}
	storedName := shortRandHex() + "-" + clean
	abs := filepath.Join(dir, storedName)
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", 0, fmt.Errorf("创建附件文件失败：%w", err)
	}
	n, copyErr := io.Copy(f, io.LimitReader(r, limit+1))
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(abs)
		return "", 0, fmt.Errorf("写入附件失败：%w", copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(abs)
		return "", 0, fmt.Errorf("关闭附件失败：%w", closeErr)
	}
	if n > limit {
		_ = os.Remove(abs)
		return "", 0, ErrTooLarge
	}
	rel := filepath.ToSlash(filepath.Join(uuid, "attachments", storedName))
	return rel, n, nil
}

// AttachmentAbsPath 把库里记录的 relPath 解析成 .tmp 下的绝对路径，并检查是否越界。
func AttachmentAbsPath(l *Layout, relPath string) (string, error) {
	if l == nil {
		return "", errors.New("工作区布局未初始化")
	}
	return SafeJoin(l.CurrentTmpDir(), relPath)
}

// AttachmentExists 报告附件文件此刻是否还存在于磁盘（清理 .tmp 后会变成 false）。
func AttachmentExists(l *Layout, relPath string) bool {
	abs, err := AttachmentAbsPath(l, relPath)
	if err != nil {
		return false
	}
	return fileExists(abs)
}

// DeleteAttachmentFile 从 .tmp 删除附件文件；文件本就不存在时不报错。路径越界返回 ErrOutsideRoot。
func DeleteAttachmentFile(l *Layout, relPath string) error {
	abs, err := AttachmentAbsPath(l, relPath)
	if err != nil {
		return err
	}
	if err := os.Remove(abs); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func shortRandHex() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "att"
	}
	return hex.EncodeToString(b)
}
