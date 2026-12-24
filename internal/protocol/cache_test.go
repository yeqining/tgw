package protocol

import (
	"testing"

	"tgw/internal/model"
)

func TestCacheCounters(t *testing.T) {
	for _, tc := range []struct {
		p        model.Protocol
		usage    string
		in, read int64
	}{
		{model.ProtocolOpenAI, `{"prompt_tokens":101,"prompt_cache_hit_tokens":90,"prompt_cache_miss_tokens":11}`, 101, 90},
		{model.ProtocolOpenAI, `{"prompt_tokens":100,"prompt_tokens_details":{"cached_tokens":0}}`, 100, 0},
		{model.ProtocolResponses, `{"input_tokens":51,"input_tokens_details":{"cached_tokens":7}}`, 51, 7},
		{model.ProtocolAnthropic, `{"input_tokens":2,"cache_read_input_tokens":101,"cache_creation_input_tokens":9}`, 112, 101},
	} {
		u := ExtractUsage(tc.p, []byte(`{"usage":`+tc.usage+`}`))
		if u.Input == nil || *u.Input != tc.in || u.CacheReadTokens == nil || *u.CacheReadTokens != tc.read {
			t.Fatalf("%s %+v", tc.usage, u)
		}
	}
	w := NewWatch(model.ProtocolAnthropic, false)
	w.Observe(Event{Data: []byte(`{"type":"message_start","message":{"usage":{"input_tokens":5,"cache_read_input_tokens":40}}}`)})
	for range 2 {
		w.Observe(Event{Data: []byte(`{"type":"message_delta","usage":{"cache_creation_input_tokens":12,"output_tokens":2}}`)})
	}
	if *w.Usage.Input != 57 || *w.Usage.CacheWriteTokens != 12 || *w.Usage.CacheReadTokens != 40 {
		t.Fatal("累计事件重复或覆盖")
	}
	o := NewWatch(model.ProtocolOpenAI, true)
	o.Observe(Event{Data: []byte(`{"choices":[],"usage":{"prompt_tokens":50,"prompt_tokens_details":{"cached_tokens":30}}}`)})
	if *o.Usage.CacheReadTokens != 30 || o.Usage.CacheWriteTokens != nil || *o.Usage.Input != 50 {
		t.Fatal("流式缓存统计不正确")
	}
}
