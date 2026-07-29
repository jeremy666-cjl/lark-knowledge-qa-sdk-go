// Package main 演示最短流式用法：消费答案文本并取得最终结构化结果。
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

	stream, err := client.Stream(ctx, &knowledgeqa.Request{Query: query})
	if err != nil {
		log.Fatalf("open stream: %v", err)
	}
	defer stream.Close()

	for stream.Next() {
		fmt.Print(stream.TextDelta())
	}
	if err := stream.Err(); err != nil {
		log.Fatalf("stream error: %v", err)
	}

	result, err := stream.FinalResponse()
	if err != nil {
		log.Fatalf("final response: %v", err)
	}
	fmt.Printf("\n\n--- 完成，共 %d 个 output items ---\n", len(result.OutputItems))
}
