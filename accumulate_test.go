package knowledgeqa

import "testing"

func TestAccumulator_DeltaAppendText(t *testing.T) {
	acc := newItemAccumulator(true)
	acc.apply(&OutputItem{ItemID: 1, Event: ItemAdded, Type: ItemMessage, Text: "a"})
	acc.apply(&OutputItem{ItemID: 1, Event: ItemUpdated, Type: ItemMessage, Text: "b"})
	acc.apply(&OutputItem{ItemID: 1, Event: ItemDone, Type: ItemMessage, Text: "c"})
	items := acc.build()
	if len(items) != 1 || items[0].Text != "abc" {
		t.Fatalf("got %q", items[0].Text)
	}
}

func TestAccumulator_FullReplaceText(t *testing.T) {
	acc := newItemAccumulator(false)
	acc.apply(&OutputItem{ItemID: 1, Event: ItemAdded, Type: ItemMessage, Text: "a"})
	acc.apply(&OutputItem{ItemID: 1, Event: ItemUpdated, Type: ItemMessage, Text: "ab"})
	acc.apply(&OutputItem{ItemID: 1, Event: ItemDone, Type: ItemMessage, Text: "abc"})
	if got := acc.build()[0].Text; got != "abc" {
		t.Fatalf("full replace got %q", got)
	}
}

func TestAccumulator_AnnotationDedupKeepsOrder(t *testing.T) {
	acc := newItemAccumulator(true)
	acc.apply(&OutputItem{ItemID: 1, Event: ItemAdded, Type: ItemMessage, Text: "",
		Annotations: []*Annotation{mkAnn(AnnotationRef, "ref_1")}})
	acc.apply(&OutputItem{ItemID: 1, Event: ItemUpdated, Type: ItemMessage, Text: "",
		Annotations: []*Annotation{
			mkAnn(AnnotationRef, "ref_1"), // 重复，应去重
			mkAnn(AnnotationRef, "ref_2"), // 新增
		}})
	anns := acc.build()[0].Annotations
	if len(anns) != 2 {
		t.Fatalf("got %d annotations, want 2", len(anns))
	}
	if anns[0].Key != "ref_1" || anns[1].Key != "ref_2" {
		t.Fatalf("order: %s %s", anns[0].Key, anns[1].Key)
	}
}

func TestAccumulator_ItemOrderPreserved(t *testing.T) {
	acc := newItemAccumulator(true)
	acc.apply(&OutputItem{ItemID: 1, Event: ItemAdded, Type: ItemReasoning})
	acc.apply(&OutputItem{ItemID: 2, Event: ItemAdded, Type: ItemToolCall})
	acc.apply(&OutputItem{ItemID: 3, Event: ItemAdded, Type: ItemMessage})
	items := acc.build()
	if len(items) != 3 || items[0].ItemID != 1 || items[1].ItemID != 2 || items[2].ItemID != 3 {
		t.Fatalf("order: %v", itemIDs(items))
	}
}

func TestAccumulator_DoneBeforeAddedFallback(t *testing.T) {
	acc := newItemAccumulator(true)
	// Updated/Done 先于 Added（兜底：按 Added 初始化）
	acc.apply(&OutputItem{ItemID: 1, Event: ItemDone, Type: ItemMessage, Text: "x"})
	items := acc.build()
	if len(items) != 1 || items[0].Text != "x" {
		t.Fatalf("got %v", items)
	}
}

func TestAccumulator_DeltaItemDoneDoesNotOverwrite(t *testing.T) {
	// delta 模式下 ItemDone 携带的是最后一段 delta，必须追加而非覆盖
	acc := newItemAccumulator(true)
	acc.apply(&OutputItem{ItemID: 1, Event: ItemAdded, Type: ItemMessage, Text: "foo"})
	acc.apply(&OutputItem{ItemID: 1, Event: ItemUpdated, Type: ItemMessage, Text: "bar"})
	acc.apply(&OutputItem{ItemID: 1, Event: ItemDone, Type: ItemMessage, Text: "baz"})
	if got := acc.build()[0].Text; got != "foobarbaz" {
		t.Fatalf("got %q", got)
	}
}

func itemIDs(items []*OutputItem) []int {
	ids := make([]int, len(items))
	for i, it := range items {
		ids[i] = it.ItemID
	}
	return ids
}
