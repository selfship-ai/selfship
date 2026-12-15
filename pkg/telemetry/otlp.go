package telemetry

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"strings"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// Encoding is the wire format of an OTLP/HTTP body.
type Encoding int

const (
	EncodingUnknown Encoding = iota
	EncodingProtobuf
	EncodingJSON
)

// ContentType is the response Content-Type for an encoding.
func (e Encoding) ContentType() string {
	if e == EncodingJSON {
		return "application/json"
	}
	return "application/x-protobuf"
}

// ErrUnsupportedMediaType means the Content-Type is not an OTLP/HTTP encoding.
var ErrUnsupportedMediaType = errors.New("telemetry: content type must be application/x-protobuf or application/json")

// ErrTooLarge means a body is larger than the limit once decompressed.
var ErrTooLarge = errors.New("telemetry: body too large")

// EncodingFor reads an OTLP/HTTP Content-Type header.
func EncodingFor(contentType string) (Encoding, error) {
	mt, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return EncodingUnknown, ErrUnsupportedMediaType
	}
	switch mt {
	case "application/x-protobuf", "application/protobuf":
		return EncodingProtobuf, nil
	case "application/json":
		return EncodingJSON, nil
	default:
		return EncodingUnknown, ErrUnsupportedMediaType
	}
}

// ReadBody reads an OTLP/HTTP body, gunzipping it when contentEncoding is
// gzip. limit caps the decompressed size, so a small compressed body cannot
// expand without bound.
func ReadBody(r io.Reader, contentEncoding string, limit int64) ([]byte, error) {
	switch strings.ToLower(strings.TrimSpace(contentEncoding)) {
	case "", "identity":
	case "gzip":
		zr, err := gzip.NewReader(r)
		if err != nil {
			return nil, fmt.Errorf("telemetry: gzip: %w", err)
		}
		defer zr.Close()
		r = zr
	default:
		return nil, fmt.Errorf("telemetry: unsupported content encoding %q", contentEncoding)
	}
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, fmt.Errorf("telemetry: read body: %w", err)
	}
	if int64(len(body)) > limit {
		return nil, ErrTooLarge
	}
	return body, nil
}

// DecodeLogs decodes an ExportLogsServiceRequest into records.
//
// The request message is only `repeated ResourceLogs resource_logs = 1`, so
// it is unwrapped here and each ResourceLogs is decoded with the generated
// type. That keeps the collector service packages, and gRPC with them, out of
// the build.
func DecodeLogs(body []byte, enc Encoding) ([]Record, error) {
	var resources []*logspb.ResourceLogs
	switch enc {
	case EncodingProtobuf:
		b := body
		for len(b) > 0 {
			num, typ, n := protowire.ConsumeTag(b)
			if n < 0 {
				return nil, fmt.Errorf("telemetry: decode logs: %w", protowire.ParseError(n))
			}
			b = b[n:]
			if num == 1 && typ == protowire.BytesType {
				v, m := protowire.ConsumeBytes(b)
				if m < 0 {
					return nil, fmt.Errorf("telemetry: decode logs: %w", protowire.ParseError(m))
				}
				rl := &logspb.ResourceLogs{}
				if err := proto.Unmarshal(v, rl); err != nil {
					return nil, fmt.Errorf("telemetry: decode resource logs: %w", err)
				}
				resources = append(resources, rl)
				b = b[m:]
				continue
			}
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return nil, fmt.Errorf("telemetry: decode logs: %w", protowire.ParseError(m))
			}
			b = b[m:]
		}
	case EncodingJSON:
		var req struct {
			ResourceLogs []json.RawMessage `json:"resourceLogs"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, fmt.Errorf("telemetry: decode logs json: %w", err)
		}
		opts := protojson.UnmarshalOptions{DiscardUnknown: true}
		for _, raw := range req.ResourceLogs {
			rl := &logspb.ResourceLogs{}
			if err := opts.Unmarshal(raw, rl); err != nil {
				return nil, fmt.Errorf("telemetry: decode resource logs json: %w", err)
			}
			resources = append(resources, rl)
		}
	default:
		return nil, ErrUnsupportedMediaType
	}

	var out []Record
	for _, rl := range resources {
		res := Resource{Attrs: attrs(rl.GetResource().GetAttributes())}
		for _, sl := range rl.GetScopeLogs() {
			scope := Scope{Name: sl.GetScope().GetName(), Version: sl.GetScope().GetVersion()}
			for _, lr := range sl.GetLogRecords() {
				out = append(out, Record{
					Signal:   SignalLogs,
					Resource: res,
					Scope:    scope,
					Time:     recordTime(lr),
					Body:     bodyText(lr.GetBody()),
					Attrs:    attrs(lr.GetAttributes()),
				})
			}
		}
	}
	return out, nil
}

// EmptyResponse is a full-success Export*ServiceResponse. Both responses
// have only an optional partial_success field, so an empty message serves
// logs, metrics and traces.
func EmptyResponse(enc Encoding) []byte {
	if enc == EncodingJSON {
		return []byte("{}")
	}
	return nil
}

func recordTime(lr *logspb.LogRecord) time.Time {
	ns := lr.GetTimeUnixNano()
	if ns == 0 {
		ns = lr.GetObservedTimeUnixNano()
	}
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, int64(ns)).UTC()
}

func bodyText(v *commonpb.AnyValue) string {
	if s, ok := anyValue(v).(string); ok {
		return s
	}
	return ""
}

func attrs(kvs []*commonpb.KeyValue) Attrs {
	out := make(Attrs, len(kvs))
	for _, kv := range kvs {
		if kv.GetKey() == "" {
			continue
		}
		out[kv.GetKey()] = anyValue(kv.GetValue())
	}
	return out
}

func anyValue(v *commonpb.AnyValue) any {
	if v == nil {
		return nil
	}
	switch x := v.GetValue().(type) {
	case *commonpb.AnyValue_StringValue:
		return x.StringValue
	case *commonpb.AnyValue_BoolValue:
		return x.BoolValue
	case *commonpb.AnyValue_IntValue:
		return x.IntValue
	case *commonpb.AnyValue_DoubleValue:
		return x.DoubleValue
	case *commonpb.AnyValue_BytesValue:
		return bytes.Clone(x.BytesValue)
	case *commonpb.AnyValue_ArrayValue:
		vals := x.ArrayValue.GetValues()
		out := make([]any, 0, len(vals))
		for _, e := range vals {
			out = append(out, anyValue(e))
		}
		return out
	case *commonpb.AnyValue_KvlistValue:
		return map[string]any(attrs(x.KvlistValue.GetValues()))
	default:
		return nil
	}
}
