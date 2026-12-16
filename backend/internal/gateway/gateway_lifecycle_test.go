package gateway

import (
	"context"
	"testing"

	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

func TestGatewayLifecycleAndMetadataMethods(t *testing.T) {
	g := &AnthropicGateway{logger: testLogger()}
	if err := g.Init(nil); err != nil {
		t.Fatalf("Init returned error: %v", err)
	}
	if g.stdPool == nil || g.fpPool == nil || g.clientPool == nil || g.registry == nil || g.sidecar == nil || g.tokenMgr == nil {
		t.Fatalf("Init did not initialize all dependencies: %#v", g)
	}
	if g.Info().ID != PluginID {
		t.Fatalf("Info ID = %q", g.Info().ID)
	}
	if g.Platform() != PluginPlatform {
		t.Fatalf("Platform = %q", g.Platform())
	}
	if d, err := g.Describe(t.Context()); err != nil || d.Validate() != nil || len(d.Templates) == 0 {
		t.Fatal("missing execution templates", err)
	}
	if len(g.Routes()) == 0 {
		t.Fatalf("Routes returned empty list")
	}
	if err := g.Start(context.Background()); err != nil {
		t.Fatalf("Start returned error: %v", err)
	}
	if err := g.Stop(context.Background()); err != nil {
		t.Fatalf("Stop returned error: %v", err)
	}
}

func TestGatewayHandleWebSocketNotSupported(t *testing.T) {
	g := &AnthropicGateway{}
	if _, err := g.HandleWebSocket(context.Background(), nil); err != sdk.ErrNotSupported {
		t.Fatalf("HandleWebSocket error = %v, want ErrNotSupported", err)
	}
}
