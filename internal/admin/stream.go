package admin

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// hub 是实时变更的推送中心（contracts/dashboard-api.md 第 11 节）。
// 推送只负责通知，看板收到事件后重新拉取数据。
type hub struct {
	mu    sync.Mutex
	subs  map[chan string]struct{}
	dirty map[string]bool
	// pendingTasks 是这一秒内变化过的任务编号，tasks.changed 发出时带上（见 publishTaskChanged）。
	pendingTasks taskIDs
}

func newHub() *hub {
	return &hub{subs: map[chan string]struct{}{}, dirty: map[string]bool{}}
}

// publish 立即推送一条事件。
func (h *hub) publish(event, data string) {
	h.send("event: " + event + "\ndata: " + data + "\n\n")
}

// publishLater 标记一类事件有变化，由 run 每秒合并发出一次，
// 避免调用高峰时看板被频繁触发重新拉取。
func (h *hub) publishLater(event string) {
	h.mu.Lock()
	h.dirty[event] = true
	h.mu.Unlock()
}

// publishTaskChanged 合并一次「这些任务变了」的通知（contracts/dashboard-api.md 第 6 节：tasks.changed
// 带任务编号，每秒合并一次）。同一秒内的编号累积成一个并集，去重、升序；超过上限时只保留最近的
// （看板收到后本就要重新拉取列表，丢几个编号只会让它多拉一次详情）。
// 调度器在它的循环 goroutine 里调用它，不能阻塞。
func (h *hub) publishTaskChanged(taskID int64) {
	h.mu.Lock()
	h.pendingTasks.add(taskID)
	h.dirty["tasks.changed"] = true
	h.mu.Unlock()
}

// taskIDs 是一段时间内变化过的任务编号的集合（有序数组，占用小）。
type taskIDs struct {
	ids []int64
}

// maxTaskIDs 是一次 tasks.changed 事件里任务编号的上限。
const maxTaskIDs = 200

func (t *taskIDs) add(id int64) {
	for _, v := range t.ids {
		if v == id {
			return
		}
	}
	t.ids = append(t.ids, id)
	if len(t.ids) > maxTaskIDs {
		t.ids = t.ids[len(t.ids)-maxTaskIDs:]
	}
}

// take 取出全部编号（升序）并清空。
func (t *taskIDs) take() []int64 {
	sort.Slice(t.ids, func(i, j int) bool { return t.ids[i] < t.ids[j] })
	out := t.ids
	t.ids = nil
	return out
}

// run 每秒把标记过的事件合并发出，直到 ctx 结束。
func (h *hub) run(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.mu.Lock()
			pending := h.dirty
			h.dirty = map[string]bool{}
			ids := h.pendingTasks.take()
			h.mu.Unlock()
			for event := range pending {
				data := "{}"
				if event == "tasks.changed" && len(ids) > 0 {
					data = `{"taskIds":[` + joinInt64(ids) + `]}`
				}
				h.send("event: " + event + "\ndata: " + data + "\n\n")
			}
		}
	}
}

func joinInt64(ids []int64) string {
	var b strings.Builder
	for i, id := range ids {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatInt(id, 10))
	}
	return b.String()
}

func (h *hub) send(msg string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- msg:
		default: // 慢的订阅者丢掉这一条；它下一次拉取时仍会看到最新状态
		}
	}
}

func (h *hub) subscribe() (ch chan string, cancel func()) {
	ch = make(chan string, 16)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}
}

// handleStream 处理 GET /api/stream（SSE）。
func (h *hub) handleStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "no_streaming", "当前连接不支持事件流")
		return
	}
	ch, cancel := h.subscribe()
	defer cancel()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "retry: 2000\n\n")
	flusher.Flush()
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-ch:
			fmt.Fprint(w, msg)
			flusher.Flush()
		case <-ping.C:
			fmt.Fprint(w, "event: ping\ndata: \n\n")
			flusher.Flush()
		}
	}
}
