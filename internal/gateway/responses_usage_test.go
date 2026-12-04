package gateway

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/provider"
)

// segoNoDetails is what sego's relay answered a streamed deepseek-v4.1-flash
// reply that reasoned nothing with, as Grok Build read it: the usage has no
// output_tokens_details at all, where OpenAI's own always sends one, and the
// client ended the turn with "Couldn't read the response: serialization
// error: missing field `output_tokens_details`".
const segoNoDetails = `{"type":"response.completed","sequence_number":9,"response":{"id":"resp_1","object":"response","status":"completed","model":"deepseek-v4.1-flash","output":[],"usage":{"input_tokens":33,"input_tokens_details":{"cached_tokens":0},"output_tokens":3,"total_tokens":36}}}`

// segoWholeNoDetails is the same reply sent as one body.
const segoWholeNoDetails = `{"id":"resp_1","object":"response","status":"completed","model":"deepseek-v4.1-flash","output":[],"usage":{"input_tokens":33,"input_tokens_details":{"cached_tokens":0},"output_tokens":3,"total_tokens":36}}`

// A relayed Responses reply whose usage left a details object out goes to
// the client with it, both streamed and whole: without it a client whose
// Usage has the field required drops the whole turn (seen on sego's
// deepseek-v4.1-flash and zai-codingplan's glm-5.3-flash).
func TestRelayedUsageGetsTheDetailsItLeavesOut(t *testing.T) {
	fresh(t)
	up := &scripted{replies: []reply{
		{200, "text/event-stream", sse("event: response.completed\ndata: " + segoNoDetails)},
		{200, "", segoWholeNoDetails},
	}}
	scriptedOn(t, "relay", provider.Responses, up)
	if err := provider.SaveGroup(provider.Group{Name: "G", Members: []string{"relay/m"}, Routing: provider.Ordered}); err != nil {
		t.Fatal(err)
	}

	_, streamed := post(t, "/v1/responses", `{"model":"group/g","input":"hi","stream":true}`)
	var ev map[string]any
	for _, line := range strings.Split(streamed, "\n") {
		d, ok := strings.CutPrefix(line, "data: ")
		if !ok || !strings.Contains(d, "response.completed") {
			continue
		}
		if err := json.Unmarshal([]byte(d), &ev); err != nil {
			t.Fatalf("%s: %v", d, err)
		}
	}
	if ev == nil {
		t.Fatalf("no response.completed event in %s", streamed)
	}
	resp, _ := ev["response"].(map[string]any)
	u, _ := resp["usage"].(map[string]any)
	details, ok := u["output_tokens_details"].(map[string]any)
	if !ok {
		t.Fatalf("output_tokens_details not filled in: %v", u)
	}
	if _, ok := details["reasoning_tokens"]; !ok {
		t.Fatalf("reasoning_tokens not filled in: %v", details)
	}

	// a reply that came whole is completed the same way
	_, whole := post(t, "/v1/responses", `{"model":"group/g","input":"hi"}`)
	var w map[string]any
	if err := json.Unmarshal([]byte(whole), &w); err != nil {
		t.Fatalf("%s: %v", whole, err)
	}
	wu, _ := w["usage"].(map[string]any)
	if _, ok := wu["output_tokens_details"].(map[string]any); !ok {
		t.Fatalf("whole reply's output_tokens_details not filled in: %s", whole)
	}
}

// A reply that already carries the details goes as it came, byte for byte.
func TestRelayedUsageKeptWhenWhole(t *testing.T) {
	fresh(t)
	const withDetails = `{"type":"response.completed","response":{"id":"resp_1","status":"completed","model":"m","output":[],"usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":4},"output_tokens":7,"output_tokens_details":{"reasoning_tokens":5},"total_tokens":17}}}`
	up := &scripted{replies: []reply{{200, "text/event-stream", sse("event: response.completed\ndata: " + withDetails)}}}
	scriptedOn(t, "relay", provider.Responses, up)
	if err := provider.SaveGroup(provider.Group{Name: "G", Members: []string{"relay/m"}, Routing: provider.Ordered}); err != nil {
		t.Fatal(err)
	}
	_, got := post(t, "/v1/responses", `{"model":"group/g","input":"hi","stream":true}`)
	if !strings.Contains(got, `"reasoning_tokens":5`) {
		t.Fatalf("the details as they came are lost: %s", got)
	}
	if strings.Count(got, "output_tokens_details") != 1 {
		t.Fatalf("the details were written twice: %s", got)
	}
}
