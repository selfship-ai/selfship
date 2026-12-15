package telemetry

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"os"
	"testing"

	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

const fixture = "providers/claudecode/testdata/logs.json"

func readFixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// protobufBody re-encodes the JSON fixture as an ExportLogsServiceRequest.
func protobufBody(t *testing.T, jsonBody []byte) []byte {
	t.Helper()
	var req struct {
		ResourceLogs []json.RawMessage `json:"resourceLogs"`
	}
	if err := json.Unmarshal(jsonBody, &req); err != nil {
		t.Fatal(err)
	}
	var out []byte
	// An unknown field before the real one must be skipped.
	out = protowire.AppendTag(out, 9, protowire.VarintType)
	out = protowire.AppendVarint(out, 42)
	for _, raw := range req.ResourceLogs {
		rl := &logspb.ResourceLogs{}
		if err := protojson.Unmarshal(raw, rl); err != nil {
			t.Fatal(err)
		}
		b, err := proto.Marshal(rl)
		if err != nil {
			t.Fatal(err)
		}
		out = protowire.AppendTag(out, 1, protowire.BytesType)
		out = protowire.AppendBytes(out, b)
	}
	return out
}

func TestDecodeLogsJSONAndProtobufAgree(t *testing.T) {
	jsonBody := readFixture(t)
	fromJSON, err := DecodeLogs(jsonBody, EncodingJSON)
	if err != nil {
		t.Fatal(err)
	}
	fromProto, err := DecodeLogs(protobufBody(t, jsonBody), EncodingProtobuf)
	if err != nil {
		t.Fatal(err)
	}
	if len(fromJSON) != 10 || len(fromProto) != len(fromJSON) {
		t.Fatalf("records: json %d, protobuf %d, want 10", len(fromJSON), len(fromProto))
	}
	for i := range fromJSON {
		j, p := fromJSON[i], fromProto[i]
		if j.Attrs.Str("event.name") != p.Attrs.Str("event.name") || j.Body != p.Body || !j.Time.Equal(p.Time) {
			t.Fatalf("record %d differs: %+v vs %+v", i, j, p)
		}
	}
	r := fromJSON[0]
	if r.Signal != SignalLogs || r.Resource.Attrs.Str("service.name") != "claude-code" {
		t.Fatalf("resource = %+v", r.Resource)
	}
	if r.Scope.Name != "com.anthropic.claude_code.events" || r.Scope.Version == "" {
		t.Fatalf("scope = %+v", r.Scope)
	}
	if r.Time.IsZero() {
		t.Fatal("record time not decoded")
	}
	// OTLP JSON sends int64 as strings; they decode as integers.
	if seq, ok := fromJSON[1].Attrs.Int("event.sequence"); !ok || seq != 17 {
		t.Fatalf("event.sequence = %v %v", seq, ok)
	}
}

func TestReadBodyGzipAndLimit(t *testing.T) {
	raw := bytes.Repeat([]byte("a"), 1000)
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(raw)
	_ = zw.Close()

	got, err := ReadBody(bytes.NewReader(gz.Bytes()), "gzip", 1000)
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("gzip body: %v, %d bytes", err, len(got))
	}
	// The limit applies after decompression.
	if _, err := ReadBody(bytes.NewReader(gz.Bytes()), "gzip", 999); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over limit: %v", err)
	}
	if _, err := ReadBody(bytes.NewReader(raw), "br", 2000); err == nil {
		t.Fatal("unknown encoding accepted")
	}
	if _, err := ReadBody(bytes.NewReader(raw), "", 2000); err != nil {
		t.Fatal(err)
	}
}

func TestEncodingFor(t *testing.T) {
	cases := map[string]Encoding{
		"application/x-protobuf":          EncodingProtobuf,
		"application/json":                EncodingJSON,
		"application/json; charset=utf-8": EncodingJSON,
	}
	for ct, want := range cases {
		got, err := EncodingFor(ct)
		if err != nil || got != want {
			t.Fatalf("%q: %v %v", ct, got, err)
		}
	}
	for _, ct := range []string{"", "text/plain", "application/grpc"} {
		if _, err := EncodingFor(ct); !errors.Is(err, ErrUnsupportedMediaType) {
			t.Fatalf("%q accepted", ct)
		}
	}
}

func TestDecodeLogsRejectsGarbage(t *testing.T) {
	if _, err := DecodeLogs([]byte("{"), EncodingJSON); err == nil {
		t.Fatal("bad json accepted")
	}
	if _, err := DecodeLogs([]byte{0x0a, 0xff}, EncodingProtobuf); err == nil {
		t.Fatal("bad protobuf accepted")
	}
	recs, err := DecodeLogs([]byte(`{}`), EncodingJSON)
	if err != nil || len(recs) != 0 {
		t.Fatalf("empty request: %v %v", recs, err)
	}
}

func TestAttrsTolerateStrings(t *testing.T) {
	a := Attrs{"n": "86", "f": "0.5", "b": "true", "i": int64(3), "d": 2.6, "bad": "x"}
	if n, ok := a.Int("n"); !ok || n != 86 {
		t.Fatal("string int")
	}
	if n, ok := a.Int("d"); !ok || n != 3 {
		t.Fatal("float to int rounds")
	}
	if f, ok := a.Float("f"); !ok || f != 0.5 {
		t.Fatal("string float")
	}
	if b, ok := a.Bool("b"); !ok || !b {
		t.Fatal("string bool")
	}
	if _, ok := a.Int("bad"); ok {
		t.Fatal("non-number parsed")
	}
	if a.Str("i") != "3" || a.Str("missing") != "" {
		t.Fatal("Str formatting")
	}
}
