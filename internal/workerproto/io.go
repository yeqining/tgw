package workerproto

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"sync"
)

// LineReader 从管道按行读取协议帧，逐行限长（契约第 2 节：读取时即限长，超限拒绝）。
//
// 它不用 bufio.Scanner：Scanner 在超长时会静默结束（ErrTooLong 只作为 error 返回），
// 这里要明确区分「对端关闭（EOF）」与「一帧超长（协议错误）」。
type LineReader struct {
	r *bufio.Reader
}

// NewLineReader 包一个读取器。
func NewLineReader(r io.Reader) *LineReader {
	return &LineReader{r: bufio.NewReaderSize(r, 64*1024)}
}

// ReadLine 读一行（去掉末尾的 \n，容忍 \r\n）。返回的切片不共享内部缓冲。
//
//   - io.EOF：在行首读到 EOF（对端正常关闭）。返回 ErrEof。
//   - 行未结束就遇到 EOF：截断，返回 ErrProtocol 包装 io.ErrUnexpectedEOF。
//   - 超过 MaxFrame 字节还没遇到换行：返回 ErrFrameTooLong（并把该行剩余部分丢弃，避免把半行当帧）。
func (l *LineReader) ReadLine() ([]byte, error) {
	var buf []byte
	for {
		chunk, err := l.r.ReadSlice('\n')
		if len(chunk) > 0 {
			if len(buf)+len(chunk) > MaxFrame+2 { // 留 \r\n 的余量，判断时按去掉行尾后的长度
				// 已确定超长：丢弃到行尾
				for err == bufio.ErrBufferFull {
					_, err = l.r.ReadSlice('\n')
				}
				return nil, protoErrWrap(ErrFrameTooLong, "一帧超过 %d 字节", MaxFrame)
			}
			buf = append(buf, chunk...)
		}
		if err == nil {
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			if len(buf) == 0 {
				return nil, ErrEof
			}
			// 有内容但没有换行：截断
			return nil, protoErrWrap(io.ErrUnexpectedEOF, "帧在换行之前被截断（已收 %d 字节）", len(buf))
		}
		return nil, err
	}
	buf = bytes.TrimSuffix(buf, []byte("\n"))
	buf = bytes.TrimSuffix(buf, []byte("\r"))
	return buf, nil
}

// Writer 逐帧写到一个管道（逐帧冲刷）。多个 goroutine 可能同时写（例如回复与 ack），加锁保证整行不交错。
type Writer struct {
	mu sync.Mutex
	w  io.Writer
}

// NewWriter 包一个写入器。
func NewWriter(w io.Writer) *Writer { return &Writer{w: w} }

// WriteLine 写一帧（加 \n）。写失败（管道已关、对端退出）返回错误——调用方据此停止发起新动作，
// 不要把失败当成「已送达」。
func (w *Writer) WriteLine(line []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	buf := make([]byte, 0, len(line)+1)
	buf = append(buf, line...)
	buf = append(buf, '\n')
	for len(buf) > 0 {
		n, err := w.w.Write(buf)
		if err != nil {
			return err
		}
		buf = buf[n:]
	}
	return nil
}
