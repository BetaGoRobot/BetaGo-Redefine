package larkforward

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	im "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func msg(id, parent, kind, content string) *im.Message {
	ptr := func(s string) *string { return &s }
	return &im.Message{MessageId: ptr(id), UpperMessageId: ptr(parent), MsgType: ptr(kind), ChatId: ptr("group"), CreateTime: ptr("1792649990000"), Sender: &im.Sender{Id: ptr("alice"), IdType: ptr("open_id")}, Body: &im.MessageBody{Content: ptr(content)}}
}

func TestMergedForwardRendersQuotedOrderedTextAndRichContent(t *testing.T) {
	root := msg("outer", "", Type, `{"content":"Merged and Forwarded Message"}`)
	text := msg("a", "outer", "text", `{"text":"@_user_1 第一条"}`)
	name, key := "小明", "@_user_1"
	text.Mentions = []*im.Mention{{Key: &key, Name: &name}}
	post := msg("b", "outer", "post", `{"zh_cn":{"title":"标题","content":[[{"tag":"text","text":"第二条"},{"tag":"a","text":"链接","href":"https://example.test"},{"tag":"img","image_key":"private-key"}]]}}`)
	items := []*im.Message{text, root, post}
	before, _ := json.Marshal(items)
	b, err := Parse("outer", items)
	if err != nil {
		t.Fatal(err)
	}
	got, err := b.Text()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"合并转发", "引用", "alice", "2026-10-22", "@小明 第一条", "标题", "第二条", "https://example.test", "图片"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	if strings.Contains(got, "private-key") || strings.Contains(got, "@_user_1") || strings.Index(got, "第一条") > strings.Index(got, "第二条") {
		t.Fatal("lost order, mention binding, or exposed media key")
	}
	after, _ := json.Marshal(items)
	if string(before) != string(after) {
		t.Fatal("render mutated provider originals")
	}
}

func TestMergedForwardRendersNestedUnavailableAndDeletedMessages(t *testing.T) {
	deleted := true
	removed := msg("gone", "outer", "text", `{"text":"must-not-render"}`)
	removed.Deleted = &deleted
	b, err := Parse("outer", []*im.Message{msg("outer", "", Type, `{}`), msg("nested", "outer", Type, `{}`), msg("inside", "nested", "text", `{"text":"内部文字"}`), msg("img", "outer", "image", `{"image_key":"secret"}`), removed})
	if err != nil {
		t.Fatal(err)
	}
	got, err := b.Text()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"内部文字", "图片", "撤回"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
	if strings.Contains(got, "must-not-render") || strings.Contains(got, "secret") {
		t.Fatal("deleted or resource data became text")
	}
}

func TestMergedForwardRejectsUnboundOrAmbiguousResponse(t *testing.T) {
	for name, items := range map[string][]*im.Message{
		"missing root":       {msg("other", "", Type, `{}`)},
		"nil child":          {msg("outer", "", Type, `{}`), nil},
		"duplicate root":     {msg("outer", "", Type, `{}`), msg("outer", "", Type, `{}`)},
		"orphan":             {msg("outer", "", Type, `{}`), msg("a", "other", "text", `{}`)},
		"unbound extra":      {msg("outer", "", Type, `{}`), msg("a", "", "text", `{}`)},
		"parent not forward": {msg("outer", "", Type, `{}`), msg("a", "outer", "text", `{}`), msg("b", "a", "text", `{}`)},
		"cycle":              {msg("outer", "", Type, `{}`), msg("a", "b", Type, `{}`), msg("b", "a", Type, `{}`)},
		"extra regular":      {msg("outer", "", "text", `{}`), msg("a", "outer", "text", `{}`)},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse("outer", items); err == nil {
				t.Fatal("unbound or ambiguous response accepted")
			}
		})
	}
}

func TestMergedForwardBoundsCountDepthAndUTF8Output(t *testing.T) {
	items := []*im.Message{msg("outer", "", Type, `{}`)}
	for i := 0; i < 201; i++ {
		items = append(items, msg(fmt.Sprint(i), "outer", "text", `{}`))
	}
	if _, err := Parse("outer", items); err == nil {
		t.Fatal("unbounded item count accepted")
	}
	items = items[:1]
	parent := "outer"
	for i := 0; i < 10; i++ {
		id := fmt.Sprint(i)
		items = append(items, msg(id, parent, Type, `{}`))
		parent = id
	}
	if _, err := Parse("outer", items); err == nil {
		t.Fatal("unbounded nesting accepted")
	}
	raw, _ := json.Marshal(map[string]string{"text": strings.Repeat("雪🙂", MaxTextBytes)})
	b, err := Parse("outer", []*im.Message{msg("outer", "", Type, `{}`), msg("long", "outer", "text", string(raw))})
	if err != nil {
		t.Fatal(err)
	}
	got, err := b.Text()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > MaxTextBytes || !utf8.ValidString(got) || !strings.Contains(got, "截断") {
		t.Fatalf("invalid bounded output: bytes=%d utf8=%v", len(got), utf8.ValidString(got))
	}
}

func TestMergedForwardMalformedBodyDoesNotBecomeSuccessfulEmptyText(t *testing.T) {
	b, err := Parse("outer", []*im.Message{msg("outer", "", Type, `{}`), msg("child", "outer", "text", `[invalid`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.Text(); err == nil {
		t.Fatal("malformed body silently accepted")
	}
}

func TestMergedForwardSeparatesReplyAndContainmentEdges(t *testing.T) {
	child := msg("reply", "nested", "text", `{"text":"引用中的回复"}`)
	parent, root, thread := "previous", "discussion-root", "topic-id"
	child.ParentId = &parent
	child.RootId = &root
	child.ThreadId = &thread
	b, err := Parse("outer", []*im.Message{msg("outer", "", Type, `{}`), msg("nested", "outer", Type, `{}`), child})
	if err != nil {
		t.Fatal(err)
	}
	text, err := b.Text()
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"upper_message_id":"nested"`, `"parent_id":"previous"`, `"root_id":"discussion-root"`, `"thread_id":"topic-id"`, `"reply_target_in_record":false`, `"forward_depth":2`} {
		if !strings.Contains(text, field) {
			t.Errorf("lost distinct relation %s in %s", field, text)
		}
	}
}

func TestTruncatedForwardDoesNotClaimOmittedReplyTargetIsVisible(t *testing.T) {
	long, _ := json.Marshal(map[string]string{"text": strings.Repeat("长", MaxTextBytes)})
	first := msg("reply", "outer", "text", string(long))
	parent := "omitted"
	first.ParentId = &parent
	b, err := Parse("outer", []*im.Message{msg("outer", "", Type, `{}`), first, msg("omitted", "outer", "text", `{"text":"not-in-prompt"}`)})
	if err != nil {
		t.Fatal(err)
	}
	text, err := b.Text()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, `"reply_target_in_record":false`) || strings.Contains(text, `"message_id":"omitted"`) {
		t.Fatal("model was told omitted reply text is available")
	}
}

func TestDeletedForwardNeverExposesItsDescendants(t *testing.T) {
	deleted := true
	nested := msg("nested", "outer", Type, `{}`)
	nested.Deleted = &deleted
	items := []*im.Message{msg("outer", "", Type, `{}`), nested, msg("hidden", "nested", "text", `{"text":"must-not-render"}`)}
	b, err := Parse("outer", items)
	if err != nil {
		t.Fatal(err)
	}
	text, err := b.Text()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, "must-not-render") {
		t.Fatal("deleted forwarded subtree rendered")
	}
	items[0].Deleted = &deleted
	if b, err = Parse("outer", items); err == nil {
		if _, err = b.Text(); err == nil {
			t.Fatal("deleted root rendered")
		}
	}
}
