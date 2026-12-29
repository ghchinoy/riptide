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

	"github.com/ghchinoy/mcpkit/authutil"
	"github.com/ghchinoy/mcpkit/telemetry"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// ScopeRead authorizes read-only inspection and observation tools
	// (riptide_sessions_list, riptide_session_get, riptide_webmcp_list, browser_observe).
	ScopeRead = "riptide:read"

	// ScopeExec authorizes state-mutating and browser/agent execution tools
	// (riptide_run, riptide_webmcp_call, browser_open, browser_act, browser_close).
	ScopeExec = "riptide:exec"
)

// scopeGate wraps a typed MCP tool handler with mcpkit/authutil.RequireScope
// when requireScopes is true. Local stdio transport automatically bypasses
// OAuth scope checks so CLI developer sessions remain frictionless.
func scopeGate[In, Out any](
	requireScopes bool,
	requiredScope string,
	handler func(context.Context, *mcp.CallToolRequest, In) (*mcp.CallToolResult, Out, error),
) func(context.Context, *mcp.CallToolRequest, In) (*mcp.CallToolResult, Out, error) {
	if !requireScopes {
		return handler
	}
	return authutil.RequireScopeWithFallback(
		requiredScope,
		func(ctx context.Context, _ string) bool {
			return telemetry.TransportFromContext(ctx) == TransportStdio
		},
		handler,
	)
}
