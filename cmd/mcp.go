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

package cmd

import (
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/ghchinoy/mcpkit/netsec"
	"github.com/ghchinoy/mcpkit/telemetry"
	"github.com/ghchinoy/riptide/pkg/mcpserver"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var mcpCmd = &cobra.Command{
	GroupID: "agent",
	Use:     "mcp",
	Short:   "Run Riptide as a Model Context Protocol (MCP) server (stdio or HTTP)",
	Long: `Start Riptide as a Model Context Protocol (MCP) server for host agents such as
Antigravity, Claude Code, Cursor, or Gemini CLI.

Transports (--transport):
  stdio  Local JSON-RPC over stdin/stdout (default; all diagnostic logs go to stderr)
  http   Dual-transport Streamable HTTP (/mcp) + legacy SSE (/sse) + /healthz
         powered by mcpkit/transport and mcpkit/netsec (WriteTimeout: 0, rate
         limiting, body caps, CrossOriginProtection).

Modes (--mode):
  full          Expose both orchestration tools and low-level browser/WebMCP driver tools
                (default for stdio)
  orchestrator  Expose stateless-friendly high-level tools (riptide_sessions_list,
                riptide_session_get, riptide_webmcp_list, riptide_webmcp_call,
                riptide_run) (default for http when --mode is not explicitly set)
  driver        Expose stateful browser/WebMCP driver tools (browser_open, browser_observe,
                browser_act, browser_close). For HTTP deployments, run single-replica
                with --max-browser-handles and --browser-idle-ttl.`,
	Example: `  # Register with Antigravity (local stdio)
  agy mcp add riptide "$(command -v riptide)" mcp

  # Run orchestration tools only over stdio
  riptide mcp --mode orchestrator

  # Run dual-transport HTTP MCP server on loopback (defaults to --mode orchestrator)
  riptide mcp --transport http --listen 127.0.0.1:8084

  # Run HTTP MCP server with Mode B browser handles enabled (single-replica)
  riptide mcp --transport http --listen :8084 --mode full --max-browser-handles 8 --browser-idle-ttl 15m`,
	RunE: func(cmd *cobra.Command, _ []string) error {
		transportKind, _ := cmd.Flags().GetString("transport")
		transportKind = strings.ToLower(strings.TrimSpace(transportKind))
		if transportKind == "" {
			transportKind = mcpserver.TransportStdio
		}
		if transportKind != mcpserver.TransportStdio && transportKind != "http" {
			return fmt.Errorf("invalid --transport %q (expected stdio or http)", transportKind)
		}

		modeStr, _ := cmd.Flags().GetString("mode")
		if transportKind == "http" && !cmd.Flags().Changed("mode") {
			// Stateless Streamable HTTP defaults to Mode A (orchestrator) so
			// multi-replica / serverless deployments never assume sticky Chrome handles.
			modeStr = string(mcpserver.ModeOrchestrator)
		}
		mode, err := mcpserver.ParseMode(modeStr)
		if err != nil {
			return err
		}

		var logger *slog.Logger
		if transportKind == mcpserver.TransportStdio {
			// MCP stdio owns stdout exclusively for JSON-RPC frames.
			log.SetOutput(os.Stderr)
			logger = mcpserver.NewStdioLogger(os.Stderr)
		} else {
			logger = telemetry.NewLogger()
		}
		slog.SetDefault(logger)

		maxHandles, _ := cmd.Flags().GetInt("max-browser-handles")
		idleTTL, _ := cmd.Flags().GetDuration("browser-idle-ttl")
		if transportKind == "http" {
			if !cmd.Flags().Changed("max-browser-handles") {
				maxHandles = mcpserver.DefaultHTTPMaxBrowserHandles
			}
			if !cmd.Flags().Changed("browser-idle-ttl") {
				idleTTL = mcpserver.DefaultHTTPBrowserIdleTTL
			}
		}

		ua := viper.GetString("session.user_agent")
		if viper.GetBool("session.transparent_ua") {
			ua += " (Riptide; +https://github.com/ghchinoy/riptide)"
		}

		requireScopes, _ := cmd.Flags().GetBool("require-scopes")

		srv, err := mcpserver.New(mcpserver.Config{
			Version:              Version,
			Mode:                 mode,
			SessionsDir:          viper.GetString("sessions.dir"),
			GoogleProject:        viper.GetString("google.project"),
			GoogleLocation:       viper.GetString("google.location"),
			DefaultModel:         viper.GetString("model.name"),
			DefaultUserAgent:     ua,
			Logger:               logger,
			DefaultTransport:     transportKind,
			MaxBrowserHandles:    maxHandles,
			BrowserHandleIdleTTL: idleTTL,
			RequireAuthScopes:    requireScopes,
		})
		if err != nil {
			return fmt.Errorf("initialize MCP server: %w", err)
		}

		ctx, cancel := signal.NotifyContext(commandContext(cmd), os.Interrupt, syscall.SIGTERM)
		defer cancel()

		if transportKind == "http" {
			listenAddr, _ := cmd.Flags().GetString("listen")
			hops, _ := cmd.Flags().GetInt("trusted-proxy-hops")
			if !cmd.Flags().Changed("trusted-proxy-hops") {
				parsedHops, parseErr := netsec.ParseTrustedProxyHops(os.Getenv("TRUSTED_PROXY_HOPS"))
				if parseErr != nil {
					return parseErr
				}
				hops = parsedHops
			}
			if hops < 0 {
				return fmt.Errorf("invalid --trusted-proxy-hops %d: must be non-negative", hops)
			}
			return srv.ServeHTTP(ctx, mcpserver.HTTPConfig{
				ListenAddr:       listenAddr,
				TrustedProxyHops: hops,
			})
		}

		return srv.RunStdio(ctx)
	},
}

func init() {
	mcpCmd.Flags().String("mode", string(mcpserver.ModeFull), "Tool surface to expose: full | orchestrator | driver (defaults to orchestrator for --transport http)")
	mcpCmd.Flags().String("transport", mcpserver.TransportStdio, "Transport mode: stdio | http")
	mcpCmd.Flags().String("listen", mcpserver.DefaultHTTPListenAddr, "TCP listen address when --transport http (default 127.0.0.1:8084)")
	mcpCmd.Flags().Int("trusted-proxy-hops", 0, "Trusted X-Forwarded-For hop count in HTTP mode (falls back to TRUSTED_PROXY_HOPS env)")
	mcpCmd.Flags().Int("max-browser-handles", 0, "Maximum concurrent Mode B browser handles (0 = unlimited in stdio; defaults to 8 in http mode)")
	mcpCmd.Flags().Duration("browser-idle-ttl", 0, "Idle TTL before evicting unused Mode B handles (0 = disabled in stdio; defaults to 15m in http mode)")
	mcpCmd.Flags().Bool("require-scopes", false, "Enforce OAuth scopes (riptide:read / riptide:exec) on non-stdio transports via mcpkit/authutil.RequireScope")
	rootCmd.AddCommand(mcpCmd)
}
