package anthropic

import (
	"encoding/json"
	"testing"

	"github.com/21xthSerenade/meguri/internal/providers"
)

func TestSplitSystemImageParts(t *testing.T) {
	msgs := []providers.Message{
		{Role: "system", Content: "be helpful"},
		{Role: "user", Content: "describe this\n[Image attached: shot.png]", Parts: []providers.ContentPart{
			{Type: "text", Text: "describe this\n[Image attached: shot.png]"},
			{Type: "image_url", ImageURL: "data:image/png;base64,AAAA", Filename: "shot.png"},
		}},
		{Role: "assistant", Content: "sure"},
	}
	sys, rest := splitSystem(msgs)
	if sys != "be helpful" {
		t.Fatalf("system = %q", sys)
	}
	if len(rest) != 2 {
		t.Fatalf("rest = %d messages, want 2", len(rest))
	}
	raw, err := json.Marshal(rest[0].Content)
	if err != nil {
		t.Fatal(err)
	}
	var blocks []struct {
		Type   string `json:"type"`
		Text   string `json:"text"`
		Source *struct {
			Type      string `json:"type"`
			MediaType string `json:"media_type"`
			Data      string `json:"data"`
		} `json:"source"`
	}
	if err := json.Unmarshal(raw, &blocks); err != nil {
		t.Fatalf("user content is not a block array: %v\n%s", err, raw)
	}
	if len(blocks) != 2 || blocks[0].Type != "text" || blocks[1].Type != "image" {
		t.Fatalf("blocks = %+v", blocks)
	}
	if blocks[1].Source == nil || blocks[1].Source.MediaType != "image/png" || blocks[1].Source.Data != "AAAA" {
		t.Fatalf("image source = %+v", blocks[1].Source)
	}
	// Plain turns keep the string shape.
	if _, ok := rest[1].Content.(string); !ok {
		t.Fatalf("assistant content = %T, want string", rest[1].Content)
	}
}
