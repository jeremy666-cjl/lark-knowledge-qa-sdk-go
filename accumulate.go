package knowledgeqa

// 本文件实现 output item 的累积状态机（参考协议文档 4.2 官方消费示例 + 任务已确认约束）。
//
// 规则：
//   - 每包最多 1 个 item；item 按 item_id 首次出现顺序保序，且不交叉
//   - full 模式（enable_delta_text=false）：每次 Updated/Done 的 text 与 annotations 都是
//     截至当前的完整快照，直接整体替换
//   - delta 模式（enable_delta_text=true）：text 追加拼接；annotations 按 key 去重后追加合并；
//     ItemDone 携带的仍可能只是最后一段 delta，按追加处理，绝不覆盖
//   - 兜底：Updated/Done 在缺失 Added 时，按 Added 初始化处理（确定且可测试）

// itemAccumulator 累积流式 output items。
type itemAccumulator struct {
	deltaMode bool

	items map[int]*accItem
	order []int // item_id 首次出现顺序
}

type accItem struct {
	item        *OutputItem   // 最新 event/status/type/tool_call/references
	text        string        // 累积后的完整文本
	annotations []*Annotation // 去重合并后的 annotations
	seenKeys    map[string]bool
}

func newItemAccumulator(deltaMode bool) *itemAccumulator {
	return &itemAccumulator{deltaMode: deltaMode, items: make(map[int]*accItem)}
}

// apply 处理一帧中携带的单个 item。
func (a *itemAccumulator) apply(item *OutputItem) {
	if item == nil {
		return
	}
	id := item.ItemID
	existing, ok := a.items[id]
	if !ok {
		// 首次出现（含 Updated/Done 先于 Added 的兜底）：初始化
		anns, seen := dedupCopy(item.Annotations)
		existing = &accItem{
			item:        cloneItem(item),
			text:        item.Text,
			annotations: anns,
			seenKeys:    seen,
		}
		a.items[id] = existing
		a.order = append(a.order, id)
		return
	}

	if a.deltaMode {
		// delta：text 追加；annotations 按 key 去重追加（ItemDone 同样追加，不覆盖）
		existing.text += item.Text
		for _, ann := range item.Annotations {
			if ann == nil {
				continue
			}
			if ann.Key == "" {
				existing.annotations = append(existing.annotations, ann)
				continue
			}
			if !existing.seenKeys[ann.Key] {
				existing.seenKeys[ann.Key] = true
				existing.annotations = append(existing.annotations, ann)
			}
		}
	} else {
		// full：整体快照替换
		existing.text = item.Text
		existing.annotations, existing.seenKeys = dedupCopy(item.Annotations)
	}

	// 同步最新事件状态与工具/引用内容
	existing.item.Event = item.Event
	existing.item.Status = item.Status
	existing.item.Type = item.Type
	if item.ToolCall != nil {
		existing.item.ToolCall = item.ToolCall
	}
	if item.References != nil {
		existing.item.References = item.References
	}
	if item.ErrorMessage != "" {
		existing.item.ErrorMessage = item.ErrorMessage
	}
	if item.ErrorCode != 0 {
		existing.item.ErrorCode = item.ErrorCode
	}
}

// build 返回按首次出现顺序排列、累积完成的 items，并写回各自的 text/annotations。
func (a *itemAccumulator) build() []*OutputItem {
	out := make([]*OutputItem, 0, len(a.order))
	for _, id := range a.order {
		acc := a.items[id]
		acc.item.Text = acc.text
		acc.item.Annotations = acc.annotations
		out = append(out, acc.item)
	}
	return out
}

func cloneItem(item *OutputItem) *OutputItem {
	if item == nil {
		return nil
	}
	cp := *item
	return &cp
}

// dedupCopy 去重拷贝 annotations（按 key 去重并保持首次顺序；空 key 不去重），同时返回 seen 集合。
func dedupCopy(anns []*Annotation) ([]*Annotation, map[string]bool) {
	out := make([]*Annotation, 0, len(anns))
	seen := make(map[string]bool, len(anns))
	for _, a := range anns {
		if a == nil {
			continue
		}
		if a.Key == "" {
			out = append(out, a)
			continue
		}
		if seen[a.Key] {
			continue
		}
		seen[a.Key] = true
		out = append(out, a)
	}
	return out, seen
}
