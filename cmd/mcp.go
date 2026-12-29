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
	"syscall"

	"github.com/ghchinoy/riptide/pkg/mcpserver"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var mcpCmd = &cobra.Command{
	GroupID: "agent",
	Use:     "mcp",
	Short:   "Run Riptide as a Model Context Protocol (MCP) server over stdio",
	Long: `Start Riptide as a local stdio Model Context Protocol (MCP) server for
host agents such as Antigravity, Claude Code, Cursor, or Gemini CLI.

Modes (--mode):
  full          Expose both orchestration tools and low-level browser/WebMCP driver tools (default)
  orchestrator  Expose high-level tools (riptide_sessions_list, riptide_session_get,
                riptide_webmcp_list, riptide_webmcp_call, riptide_run)
  driver        Expose stateful browser/WebMCP driver tools (browser_open, browser_observe,
                browser_act, browser_close)

All diagnostic logs are redirected to stderr so stdout remains clean JSON-RPC.`,
	Example: `  # Register with Antigravity
  agy mcp add riptide "$(command -v riptide)" mcp

  # Run orchestration tools only
  riptide mcp --mode orchestrator

  # Run low-level browser/WebMCP driver tools only
  riptide mcp --mode driver`,
	RunE: func(cmd *cobra.Command, _ []string) error {
		// MCP stdio owns stdout exclusively for JSON-RPC frames.
		log.SetOutput(os.Stderr)
		logger := mcpserver.NewStdioLogger(os.Stderr)
		slog.SetDefault(logger)

		modeStr, _ := cmd.Flags().GetString("mode")
		mode, err := mcpserver.ParseMode(modeStr)
		if err != nil {
			return err
		}

		ua := viper.GetString("session.user_agent")
		if viper.GetBool("session.transparent_ua") {
			ua += " (Riptide; +https://github.com/ghchinoy/riptide)"
		}

		srv, err := mcpserver.New(mcpserver.Config{
			Version:          Version,
			Mode:             mode,
			SessionsDir:      viper.GetString("sessions.dir"),
			GoogleProject:    viper.GetString("google.project"),
			GoogleLocation:   viper.GetString("google.location"),
			DefaultModel:     viper.GetString("model.name"),
			DefaultUserAgent: ua,
			Logger:           logger,
			DefaultTransport: mcpserver.TransportStdio,
		})
		if err != nil {
			return fmt.Errorf("initialize MCP server: %w", err)
		}

		ctx, cancel := signal.NotifyContext(commandContext(cmd), os.Interrupt, syscall.SIGTERM)
		defer cancel()

		return srv.RunStdio(ctx)
	},
}

func init() {
	mcpCmd.Flags().String("mode", string(mcpserver.ModeFull), "Tool surface to expose: full | orchestrator | driver")
	rootCmd.AddCommand(mcpCmd)
}
