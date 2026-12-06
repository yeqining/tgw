package model

import (
	"sync"
	"time"
)

// Clock 提供墙钟与单调时钟。窗口边界用墙钟（Unix 毫秒），
// 「等待多久」用单调时钟；测试里换成可推进的实现（research.md D-12）。
type Clock interface {
	Now() int64
	NowTime() time.Time
	Mono() time.Duration
}

type realClock struct{ start time.Time }

func (realClock) Now() int64            { return time.Now().UnixMilli() }
func (realClock) NowTime() time.Time    { return time.Now() }
func (c realClock) Mono() time.Duration { return time.Since(c.start) }

// Real 返回生产环境的时钟。
func Real() Clock { return realClock{start: time.Now()} }

// Fake 是测试用的时钟：可以推进，也可以单独把墙钟回拨。
type Fake struct {
	mu   sync.Mutex
	wall time.Time
	mono time.Duration
}

// NewFake 创建一个从 start 开始的假时钟。
func NewFake(start time.Time) *Fake { return &Fake{wall: start} }

// Now 返回当前墙钟的 Unix 毫秒。
func (f *Fake) Now() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.wall.UnixMilli()
}

// NowTime 返回当前墙钟时间。
func (f *Fake) NowTime() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.wall
}

// Mono 返回自创建以来经过的单调时长。
func (f *Fake) Mono() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mono
}

// Advance 同时推进墙钟与单调时钟。
func (f *Fake) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.wall = f.wall.Add(d)
	f.mono += d
}

// SetWall 只把墙钟设为 t，单调时钟不变；用来模拟系统时间被调整。
func (f *Fake) SetWall(t time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.wall = t
}
