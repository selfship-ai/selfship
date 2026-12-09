package evaluation

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestACPUnlistedModelNamesTheFix(t *testing.T) {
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
        print(json.dumps({"jsonrpc":"2.0","id":i,"result":{"sessionId":"s1","models":{"availableModels":[{"modelId":"grok-4.7[context=256k,reasoning_effort=high,fast=true]","name":"Grok 4.7"}]}}}), flush=True)
    elif method == "session/set_model":
        print(json.dumps({"jsonrpc":"2.0","id":i,"error":{"code":-32602,"message":"Invalid params","data":"Invalid model value"}}), flush=True)
`
	path := filepath.Join(binDir, "fake-acp")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := promptACP(context.Background(), path, nil, nil, "grok-4.7[context=256k,reasoning_effort=high,fast=false]", "hi")
	if err == nil || !strings.Contains(err.Error(), "does not offer the model") || !strings.Contains(err.Error(), "Refresh models") {
		t.Fatalf("err = %v", err)
	}

	_, err = promptACP(context.Background(), path, nil, nil, "grok-4.7[context=256k,reasoning_effort=high,fast=true]", "hi")
	if err == nil || strings.Contains(err.Error(), "does not offer the model") {
		t.Fatalf("listed model got the unlisted message: %v", err)
	}
}
