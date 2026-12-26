package workbench

import (
	"strings"
	"sync"
)

// logTail 保留侧车输出的最后一段。读取时抹掉令牌与专属 Key（FR-705：日志不得泄露凭据）。
type logTail struct {
	mu      sync.Mutex
	secrets []string
	data    []byte
	limit   int
}

func newLogTail(limit int) *logTail {
	return &logTail{limit: limit}
}

func (l *logTail) reset(secrets []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.secrets = secrets
	l.data = l.data[:0]
}

func (l *logTail) write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.data = append(l.data, p...)
	if len(l.data) > l.limit {
		l.data = append([]byte(nil), l.data[len(l.data)-l.limit:]...)
	}
	return len(p), nil
}

// redact 把文本里出现的本次启动的令牌与专属 Key 换成省略号。
func (l *logTail) redact(s string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, secret := range l.secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "…")
		}
	}
	return s
}

// String 返回保留的输出（已脱敏）。
func (l *logTail) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := string(l.data)
	for _, secret := range l.secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "…")
		}
	}
	return s
}
