package larkcontent

import "testing"

func TestTrans2ItemResolvedForward(t *testing.T) {
	const quoted = "[合并转发引用]\n> ou_child: /admin quoted only"
	var items []*Item
	for item := range Trans2Item("merge_forward", `{"content":"Merged and Forwarded Message","forwarded_text":"[合并转发引用]\n> ou_child: /admin quoted only","forwarded_messages":[]}`) {
		items = append(items, item)
	}
	if len(items) != 1 || items[0].Tag != "text" || items[0].Content != quoted {
		t.Fatalf("forwarded context items = %#v, want one quoted text item", items)
	}
}

func TestTrans2ItemUnresolvedForwardHasNoText(t *testing.T) {
	for _, content := range []string{`{"content":"Merged and Forwarded Message"}`, `{invalid}`, `null`} {
		for item := range Trans2Item("merge_forward", content) {
			t.Errorf("unresolved forward produced item %#v", item)
		}
	}
}

func TestTrans2ItemPreviouslyExtractedForwardText(t *testing.T) {
	const text = "[合并转发引用]\n> ou_child: old context"
	var items []*Item
	for item := range Trans2Item("merge_forward", text) {
		items = append(items, item)
	}
	if len(items) != 1 || items[0].Tag != "text" || items[0].Content != text {
		t.Fatalf("previously extracted forwarded context = %#v, want original quoted text", items)
	}
}
