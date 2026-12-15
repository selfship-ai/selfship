package webserver

import (
	"context"
	"net/url"
	"os/exec"
	"strings"
	"time"
)

const ingestPath = "/api/v1/ingest"

// funnelRoute is one path a Tailscale Funnel origin proxies.
type funnelRoute struct {
	origin string // https://host or https://host:port
	path   string
	target string
}

// parseFunnelRoutes reads `tailscale funnel status`:
//
//	https://host.ts.net (Funnel on)
//	|-- /api/v1/ingest proxy http://127.0.0.1:45117/api/v1/ingest
func parseFunnelRoutes(status string) []funnelRoute {
	var routes []funnelRoute
	origin := ""
	for _, line := range strings.Split(status, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "https://") {
			origin = strings.Fields(line)[0]
			continue
		}
		if origin == "" || !strings.HasPrefix(line, "|--") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "|--"))
		if len(fields) == 3 && fields[1] == "proxy" {
			routes = append(routes, funnelRoute{origin: origin, path: fields[0], target: fields[2]})
		}
	}
	return routes
}

// funnelOTLPArgs returns the tailscale arguments that publish the OTLP path
// next to a published ingest path, or nil when there is nothing to do: no
// Funnel for Selfship, or the OTLP path is already published.
func funnelOTLPArgs(status string) []string {
	routes := parseFunnelRoutes(status)
	var ingest *funnelRoute
	for i, r := range routes {
		if r.path == ingestPath && strings.HasSuffix(r.target, ingestPath) && ingest == nil {
			ingest = &routes[i]
		}
	}
	if ingest == nil {
		return nil
	}
	for _, r := range routes {
		if r.origin == ingest.origin && r.path == otlpPath {
			return nil
		}
	}
	port := "443"
	if u, err := url.Parse(ingest.origin); err == nil && u.Port() != "" {
		port = u.Port()
	}
	target := strings.TrimSuffix(ingest.target, ingestPath) + otlpPath
	return []string{"funnel", "--bg", "--https=" + port, "--set-path=" + otlpPath, target}
}

func runTailscale(ctx context.Context, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, "tailscale", args...).CombinedOutput()
}

// ensureFunnelOTLP publishes /api/v1/otlp once at startup when Funnel already
// publishes /api/v1/ingest for this machine. Funnels set up before telemetry
// existed only have the ingest path, so Claude Code's exporter got a 404.
func (s *Server) ensureFunnelOTLP(ctx context.Context) {
	run := s.tailscale
	if run == nil {
		run = runTailscale
	}
	statusCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := run(statusCtx, "funnel", "status")
	if err != nil {
		s.logger.Debug("funnel otlp check skipped", "err", err)
		return
	}
	args := funnelOTLPArgs(string(out))
	if args == nil {
		s.logger.Debug("funnel otlp check: nothing to publish")
		return
	}
	setCtx, cancelSet := context.WithTimeout(ctx, 15*time.Second)
	defer cancelSet()
	if out, err := run(setCtx, args...); err != nil {
		s.logger.Warn("funnel could not publish the telemetry path; run: tailscale "+strings.Join(args, " "),
			"err", err, "output", strings.TrimSpace(string(out)))
		return
	}
	s.logger.Info("funnel published the telemetry path", "path", otlpPath)
}
