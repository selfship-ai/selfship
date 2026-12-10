package main

import (
	"fmt"
	"os"

	"github.com/selfship-ai/selfship/internal/ingestkey"
)

// runIngestKey prints the key that turns on /api/v1/ingest, creating it on
// first use. A cloud session sends it as APTSY_INGEST_KEY with
// selfship-bridge --cloud, with APTSY_INGEST_URL set to this daemon's URL.
func runIngestKey() int {
	rotate := false
	for _, arg := range os.Args[2:] {
		switch arg {
		case "--rotate":
			rotate = true
		default:
			fmt.Fprintf(os.Stderr, "ingest-key: unknown argument %q\n", arg)
			return 2
		}
	}
	var (
		key string
		err error
	)
	if rotate {
		key, err = ingestkey.Rotate()
	} else {
		key, err = ingestkey.Ensure()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println(key)
	fmt.Fprintf(os.Stderr, `
Saved in %s. The daemon reads it on each request; no restart needed.
In a cloud session, set the hook command to selfship-bridge --cloud <tool> with:
  APTSY_INGEST_URL=https://<address that reaches 127.0.0.1:45117>
  APTSY_INGEST_KEY=<the key above>
Anyone with the key can add chats to this machine. Rotate it with --rotate.
`, ingestkey.Path())
	return 0
}
