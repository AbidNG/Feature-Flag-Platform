package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	ffpsdk "github.com/feature-flag-platform/sdk-go"
)

func main() {
	baseURL := os.Getenv("FFP_BASE_URL")
	if baseURL == "" {
		baseURL = "http://localhost:8080"
	}
	sdkKey := os.Getenv("FFP_SDK_KEY")
	if sdkKey == "" {
		sdkKey = "sdk_prod_ecommerce_001"
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	client, err := ffpsdk.NewClient(ctx, ffpsdk.Config{
		SDKKey:  sdkKey,
		BaseURL: baseURL,
		OnUpdate: func(ev ffpsdk.ConfigUpdateEvent) {
			log.Printf("[SSE Update] flag=%s type=%s version=%d", ev.FlagKey, ev.Type, ev.Version)
		},
	})
	if err != nil {
		log.Fatalf("init sdk: %v", err)
	}
	defer client.Close()

	fmt.Printf("Go SDK initialized (snapshot v%d)\n", client.CachedVersion())

	for _, uid := range []string{"vip-alice", "user-123", "user-456", "legacy-bot"} {
		res := client.EvaluateWithReason("new-checkout", ffpsdk.EvalContext{
			UserID:       uid,
			Organization: "acme-corp",
		}, false)
		fmt.Printf("user=%s value=%s reason=%s\n", uid, string(res.Value), res.Reason)
		client.RecordOutcome("new-checkout", true, 9.5)
	}

	_ = client.FlushTelemetry(ctx)
	time.Sleep(100 * time.Millisecond)
}
