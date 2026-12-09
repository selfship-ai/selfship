package evaluation

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestModelsFromCapturesUsesACPParams(t *testing.T) {
	params := `[{"id":"context","value":"256k"},{"id":"reasoning_effort","value":"high"},{"id":"fast","value":"true"}]`
	models, alias := ModelsFromCaptures([]Capture{
		{Tool: "cursor", Model: "grok-4.7-high-fast", ModelID: "grok-4.7", Params: params},
		{Tool: "cursor", Model: "unknown"},
		{Tool: "cursor", Model: "composer-2.5", ModelID: "composer-2.5", Params: `[{"id":"fast","value":"false"}]`},
		{Tool: "hermes", Model: "moonshotai/kimi-k3"},
	})
	grok := "grok-4.7[context=256k,reasoning_effort=high,fast=true]"
	composer := "composer-2.5[fast=false]"
	if !has(models["cursor"], grok) || !has(models["cursor"], composer) || has(models["cursor"], "unknown") || has(models["cursor"], "grok-4.7-high-fast") {
		t.Fatalf("cursor models = %v", models["cursor"])
	}
	if alias["cursor"]["grok-4.7-high-fast"] != grok {
		t.Fatalf("alias = %v", alias["cursor"])
	}
	if !has(models["hermes"], "moonshotai/kimi-k3") {
		t.Fatalf("hermes models = %v", models["hermes"])
	}
}

func TestListModelsReadsACPCatalog(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if _, err := WriteAgentKey("cursor", "cursor-test-key"); err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	script := `#!/usr/bin/env python3
import json, sys
while True:
    line = sys.stdin.readline()
    if not line:
        break
    msg = json.loads(line)
    if "id" not in msg:
        continue
    method, i = msg.get("method"), msg["id"]
    if method == "initialize":
        print(json.dumps({"jsonrpc":"2.0","id":i,"result":{"protocolVersion":1}}), flush=True)
    elif method == "session/new":
        print(json.dumps({"jsonrpc":"2.0","id":i,"result":{"sessionId":"s1","models":{"availableModels":[
            {"modelId":"grok-4.7[context=256k,reasoning_effort=high,fast=true]","name":"grok-4.7"},
            {"modelId":"composer-2.5[fast=false]","name":"composer-2.5"}
        ]}}}), flush=True)
`
	path := filepath.Join(binDir, "cursor-agent")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	restoreLookPath(t, func(name string) (string, error) {
		if name == "cursor-agent" {
			return path, nil
		}
		return "", exec.ErrNotFound
	})
	models, err := ListModels(context.Background(), "cursor")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0] != "grok-4.7[context=256k,reasoning_effort=high,fast=true]" || models[1] != "composer-2.5[fast=false]" {
		t.Fatalf("models = %v", models)
	}
}
