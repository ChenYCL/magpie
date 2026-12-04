package gateway

import (
	"bytes"
	"encoding/json"

	"github.com/tidwall/gjson"
)

// responsesUsageTidy fills in the token counts a relayed Responses reply's
// usage leaves out, which a client reading the reply into a struct gives up
// on as a whole.
//
// A relay in front of a model that reasoned nothing answers a usage of
// {"input_tokens":33,"input_tokens_details":{"cached_tokens":0},
// "output_tokens":3,"total_tokens":36} — no output_tokens_details at all,
// where OpenAI's own always sends one — and Grok Build's client, whose Usage
// has both details required, ends the turn with "Couldn't read the response:
// serialization error: missing field `output_tokens_details`". Seen on
// sego's deepseek-v4.1-flash and zai-codingplan's glm-5.3-flash, about once
// in twenty replies each: the field goes missing exactly when nothing
// reasoned, so reasoning_tokens would have been 0.
//
// A reply that carries the fields goes as it came, byte for byte, and so does
// every event of a stream but the one that ends it.
type responsesUsageTidy struct {
	sse bool
	buf []byte // a reply that isn't a stream, held to its end
}

func (t *responsesUsageTidy) write(b []byte) []byte {
	t.buf = append(t.buf, b...)
	if !t.sse {
		return nil
	}
	out, rest := tidyEvents(t.buf, t.event)
	t.buf = rest
	return out
}

func (t *responsesUsageTidy) flush() []byte {
	b := t.buf
	t.buf = nil
	if !t.sse {
		if out, ok := t.whole(b); ok {
			return out
		}
		return b
	}
	return b
}

// event is one whole SSE event, its usage completed when it is the reply's
// end and lacks a count.
func (t *responsesUsageTidy) event(ev []byte) []byte {
	if !bodyHas(ev, `"usage"`) {
		return ev
	}
	data := eventData(ev)
	if len(data) == 0 {
		return ev
	}
	fixed, ok := completeUsage(data)
	if !ok {
		return ev
	}
	// the frame as it came, its data line the one fixed: a relay's own
	// id and retry lines, and the blank line that ends it, stay as they were
	var out []byte
	rest := ev
	for len(rest) > 0 {
		line, tail, _ := bytes.Cut(rest, []byte("\n"))
		rest = tail
		d, isData := bytes.CutPrefix(bytes.TrimRight(line, "\r"), []byte("data:"))
		if !isData {
			out = append(append(out, line...), '\n')
			continue
		}
		d = bytes.TrimPrefix(d, []byte(" "))
		if json.Valid(d) && bytes.Equal(d, data) {
			out = append(out, "data: "...)
			out = append(out, fixed...)
		} else {
			out = append(out, line...)
		}
		out = append(out, '\n')
	}
	return out
}

// whole is a reply that came in one body, its usage completed.
func (t *responsesUsageTidy) whole(b []byte) ([]byte, bool) {
	if !bodyHas(b, `"usage"`) {
		return nil, false
	}
	return completeUsage(b)
}

// completeUsage is a Responses reply or event's data with the details its
// usage leaves out, and whether it lacked any.
func completeUsage(data []byte) ([]byte, bool) {
	u := gjson.GetBytes(data, "usage")
	if !u.IsObject() {
		u = gjson.GetBytes(data, "response.usage")
	}
	if !u.IsObject() {
		return nil, false
	}
	raw := []byte(u.Raw)
	fixed := raw
	if !gjson.GetBytes(raw, "output_tokens_details").Exists() {
		fixed = withUsageField(fixed, "output_tokens_details", `{"reasoning_tokens":0}`)
	}
	if !gjson.GetBytes(raw, "input_tokens_details").Exists() {
		fixed = withUsageField(fixed, "input_tokens_details", `{"cached_tokens":0}`)
	}
	if bytes.Equal(fixed, raw) {
		return nil, false
	}
	out := make([]byte, 0, len(data)+64)
	out = append(out, data[:u.Index]...)
	out = append(out, fixed...)
	return append(out, data[u.Index+len(raw):]...), true
}

// withUsageField is the JSON object obj with name set to the JSON value, at
// its end, as a field of it.
func withUsageField(obj []byte, name, value string) []byte {
	body := bytes.TrimSpace(obj)
	if len(body) < 2 || body[len(body)-1] != '}' {
		return obj
	}
	inner := body[:len(body)-1]
	sep := ","
	if len(bytes.TrimSpace(inner)) == 1 { // "{", an object with no field yet
		sep = ""
	}
	out := make([]byte, 0, len(obj)+len(name)+len(value)+4)
	out = append(out, inner...)
	out = append(out, sep...)
	out = append(out, '"')
	out = append(out, name...)
	out = append(out, `":`...)
	out = append(out, value...)
	return append(out, '}')
}
