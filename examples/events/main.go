// Package main 演示高级事件用法：通过 RawStream + Event() 读取 reasoning/toolcall/reference/heartbeat。
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	knowledgeqa "github.com/lark-search/lark-knowledge-qa-sdk-go"
)

func main() {
	appID := os.Getenv("LARK_APP_ID")
	appSecret := os.Getenv("LARK_APP_SECRET")
	query := os.Getenv("KNOWLEDGEQA_QUERY")
	if query == "" {
		query = "飞书知识问答是什么？"
	}

	client := knowledgeqa.NewClient(appID, appSecret)
	ctx := context.Background()

	// 高级入口：自行控制 agentic/delta。这里开启 agentic 以获取结构化 output_items。
	stream, err := client.RawStream(ctx, &knowledgeqa.Request{
		Query:               query,
		EnableAgenticOutput: true,
	})
	if err != nil {
		log.Fatalf("open stream: %v", err)
	}
	defer stream.Close()

	for stream.Next() {
		switch ev := stream.Event(); ev.Kind {
		case knowledgeqa.KindItem:
			logItem(ev.Item)
		case knowledgeqa.KindHeartbeat:
			fmt.Println("[heartbeat]")
		case knowledgeqa.KindTerminal:
			fmt.Printf("[terminal] success=%v\n", ev.Success)
		}
	}
	if err := stream.Err(); err != nil {
		log.Fatalf("stream error: %v", err)
	}
}

func logItem(item *knowledgeqa.OutputItem) {
	if item == nil {
		return
	}
	switch item.Type {
	case knowledgeqa.ItemReasoning:
		fmt.Printf("[reasoning/%s] %s\n", item.Event, item.Text)
	case knowledgeqa.ItemToolCall:
		if item.ToolCall != nil && item.ToolCall.Search != nil {
			fmt.Printf("[toolcall/%s] queries=%v refs=%d\n",
				item.Event, item.ToolCall.Search.Queries, len(item.ToolCall.Search.References))
		}
	case knowledgeqa.ItemMessage:
		fmt.Printf("[message/%s] annos=%d text=%q\n",
			item.Event, len(item.Annotations), truncate(item.Text, 60))
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
