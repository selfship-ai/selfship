package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/selfship-ai/selfship/internal/apphome"

	"github.com/selfship-ai/selfship/internal/envname"

	"github.com/selfship-ai/selfship/pkg/cloudingest"
)

// selfship-bridge reads a tool's hook payload from stdin and POSTs it to the Selfship webserver.
// On failure it spools the payload for later replay by the daemon.
func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: selfship-bridge <tool-name> [hermes-home]")
		os.Exit(1)
	}

	tool := os.Args[1]
	if tool == "--cloud" {
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "usage: selfship-bridge --cloud <tool-name>")
			os.Exit(1)
		}
		runCloud(os.Args[2])
		return
	}
	webserverAddr := envname.Get("WEBSERVER_ADDR")
	if webserverAddr == "" {
		webserverAddr = "127.0.0.1:45117"
	}

	payload, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Fprintf(os.Stderr, "bridge: read stdin: %v\n", err)
		os.Exit(1)
	}
	if skipCapture(payload) {
		return
	}
	if tool == "hermes" {
		home := os.Getenv("HERMES_HOME")
		if len(os.Args) > 2 {
			home = os.Args[2]
		}
		payload = slimHermesPayload(payload, home)
	}

	url := fmt.Sprintf("http://%s/webhook/%s", webserverAddr, tool)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		spool(tool, payload)
		fmt.Fprintf(os.Stderr, "bridge: build request: %v\n", err)
		os.Exit(1)
	}
	req.Header.Set("Content-Type", "application/json")
	if tok := envname.Get("TOKEN"); tok != "" {
		req.Header.Set("X-Aptsy-Token", tok)
	}

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		spool(tool, payload)
		fmt.Fprintf(os.Stderr, "bridge: post to %s: %v (spooled)\n", url, err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode >= 300 {
		spool(tool, payload)
		fmt.Fprintf(os.Stderr, "bridge: unexpected status %d (spooled)\n", resp.StatusCode)
		os.Exit(1)
	}
}

func skipCapture(payload []byte) bool {
	return len(payload) == 0 || envname.Get("EVALUATION") == "1"
}

func runCloud(tool string) {
	payload, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Fprintf(os.Stderr, "bridge: read stdin: %v\n", err)
		os.Exit(1)
	}
	if skipCapture(payload) {
		return
	}
	ingestURL := os.Getenv("APTSY_INGEST_URL")
	if ingestURL == "" {
		ingestURL = "https://aptsy.selfship.ai"
	}
	body := cloudingest.FromHook(tool, payload)
	if err := cloudingest.Post(context.Background(), ingestURL, os.Getenv("APTSY_INGEST_KEY"), body); err != nil {
		spool(tool, payload)
		fmt.Fprintf(os.Stderr, "bridge: cloud ingest: %v (spooled)\n", err)
		os.Exit(1)
	}
}

// slimHermesPayload records which profile fired the hook and drops turn
// history. The extractor reads that profile's state.db, so the hook body
// only needs the session id and where to find it.
func slimHermesPayload(payload []byte, home string) []byte {
	var raw map[string]any
	if err := json.Unmarshal(payload, &raw); err != nil {
		return payload
	}
	if home != "" {
		raw["hermes_home"] = home
	}
	if extra, ok := raw["extra"].(map[string]any); ok {
		kept := map[string]any{}
		for _, key := range []string{"model", "interrupted", "completed"} {
			if v, ok := extra[key]; ok {
				kept[key] = v
			}
		}
		raw["extra"] = kept
	}
	out, err := json.Marshal(raw)
	if err != nil {
		return payload
	}
	return out
}

func spool(tool string, payload []byte) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	dir := apphome.In(home, "spool", tool)
	_ = os.MkdirAll(dir, 0o755)
	sum := sha256.Sum256(payload)
	name := fmt.Sprintf("%d-%s.json", time.Now().UnixNano(), hex.EncodeToString(sum[:8]))
	_ = os.WriteFile(filepath.Join(dir, name), payload, 0o600)
}
