// Package protocol 实现入站协议的相关逻辑：SSE 分帧、TGW 生成的错误、用量提取与请求头处理。
package protocol

import "bytes"

// Event 是一条完整的 SSE 事件。
type Event struct {
	// Type 是 event: 字段的值；没有时为空。
	Type string
	// Data 是 data: 字段拼接后的内容（多行以换行连接），不含「data: 」前缀。
	Data []byte
	// Raw 是这条事件的原始字节，含结尾的空行；透传时原样写给调用方。
	Raw []byte
}

// Parser 增量解析 SSE 流：事件可以在任意字节处被 TCP 包切断，也可以混用 CRLF 与 LF。
type Parser struct {
	buf      []byte
	typ      string
	data     []byte
	hasData  bool
	eventRaw []byte
}

// Push 送入一段新收到的字节，返回其中已经完整的事件。
func (p *Parser) Push(chunk []byte) []Event {
	p.buf = append(p.buf, chunk...)
	var out []Event
	for {
		line, sep, ok := cutLine(p.buf)
		if !ok {
			break
		}
		p.buf = p.buf[len(line)+len(sep):]
		p.eventRaw = append(p.eventRaw, line...)
		p.eventRaw = append(p.eventRaw, sep...)
		if len(line) == 0 {
			if p.hasData {
				out = append(out, Event{Type: p.typ, Data: p.data, Raw: p.eventRaw})
			}
			p.typ, p.data, p.hasData, p.eventRaw = "", nil, false, nil
			continue
		}
		if line[0] == ':' {
			continue // 注释行（有些服务用它做心跳）
		}
		field, value, _ := bytes.Cut(line, []byte(":"))
		if len(value) > 0 && value[0] == ' ' {
			value = value[1:]
		}
		switch string(field) {
		case "event":
			p.typ = string(value)
		case "data":
			if p.hasData {
				p.data = append(p.data, '\n')
			}
			p.data = append(p.data, value...)
			p.hasData = true
		}
	}
	return out
}

// Flush 在流结束时调用，返回最后一条没有以空行结尾的事件；没有则返回 nil。
func (p *Parser) Flush() []Event {
	if len(p.buf) == 0 && !p.hasData {
		return nil
	}
	// 补一个换行让残留的那一行可以被解析，然后把挂起的事件自己产出。
	out := p.Push([]byte("\n"))
	if p.hasData {
		out = append(out, Event{Type: p.typ, Data: p.data, Raw: p.eventRaw})
		p.typ, p.data, p.hasData, p.eventRaw = "", nil, false, nil
	}
	return out
}

// cutLine 从缓冲区开头切出一行，返回行内容、行结束符，以及是否切到了完整的行。
// 行结束符可以是 \n、\r\n 或单独的 \r；\r 出现在缓冲区末尾时无法判断后而是否还有 \n，等下一个包。
func cutLine(buf []byte) (line, sep []byte, ok bool) {
	i := bytes.IndexAny(buf, "\r\n")
	if i < 0 {
		return nil, nil, false
	}
	switch buf[i] {
	case '\n':
		return buf[:i], buf[i : i+1], true
	default: // '\r'
		if i+1 >= len(buf) {
			return nil, nil, false
		}
		if buf[i+1] == '\n' {
			return buf[:i], buf[i : i+2], true
		}
		return buf[:i], buf[i : i+1], true
	}
}

// FormatEvent 把一条事件编码成 SSE 字节。
func FormatEvent(typ string, data []byte) []byte {
	var out []byte
	if typ != "" {
		out = append(out, "event: "...)
		out = append(out, typ...)
		out = append(out, '\n')
	}
	out = append(out, "data: "...)
	out = append(out, data...)
	out = append(out, '\n', '\n')
	return out
}
