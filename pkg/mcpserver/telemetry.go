// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package mcpserver

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/ghchinoy/mcpkit/telemetry"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TransportStdio identifies the local MCP stdio transport in telemetry logs.
const TransportStdio = "stdio"

// NewStdioLogger returns a structured slog.Logger bound strictly to w (or
// os.Stderr when w is nil) so MCP stdio JSON-RPC frames on os.Stdout are never
// corrupted — even when K_SERVICE or LOG_FORMAT=json is set in the environment.
//
// When K_SERVICE is non-empty or LOG_FORMAT=json, it emits Google Cloud Logging
// compatible JSON via mcpkit/telemetry.NewCloudLoggingLogger; otherwise it
// emits human-readable text logs.
func NewStdioLogger(w io.Writer) *slog.Logger {
	if w == nil {
		w = os.Stderr
	}
	useJSON := strings.TrimSpace(os.Getenv("K_SERVICE")) != "" ||
		strings.EqualFold(strings.TrimSpace(os.Getenv("LOG_FORMAT")), "json")
	if useJSON {
		return telemetry.NewCloudLoggingLogger(w, slog.LevelInfo)
	}
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo}))
}

// defaultContextMiddleware populates transport and protocol_version metadata on
// ctx when an outer HTTP transport (such as mcpkit/transport.Multiplexer) has
// not already attached them.
func defaultContextMiddleware(defaultTransport string) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if defaultTransport != "" && telemetry.TransportFromContext(ctx) == "unknown" {
				ctx = telemetry.ContextWithTransport(ctx, defaultTransport)
			}
			if telemetry.ProtocolVersionFromContext(ctx) == "" {
				if protoVer := sessionProtocolVersion(req); protoVer != "" {
					ctx = telemetry.ContextWithProtocolVersion(ctx, protoVer)
				}
			}
			return next(ctx, method, req)
		}
	}
}

func sessionProtocolVersion(req mcp.Request) string {
	if req == nil {
		return ""
	}
	if mcp.HasParams(req) {
		if initParams, ok := req.GetParams().(*mcp.InitializeParams); ok && initParams != nil && initParams.ProtocolVersion != "" {
			return initParams.ProtocolVersion
		}
	}
	if ss, ok := req.GetSession().(*mcp.ServerSession); ok && ss != nil {
		if initParams := ss.InitializeParams(); initParams != nil && initParams.ProtocolVersion != "" {
			return initParams.ProtocolVersion
		}
	}
	return ""
}
