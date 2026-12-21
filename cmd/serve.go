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
	"encoding/json"
	"fmt"
	"os"

	"github.com/ghchinoy/riptide/pkg/viewer"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var serveCmd = &cobra.Command{
	GroupID: "viewer",
	Use:     "viewer",
	Aliases: []string{"serve"},
	Short:   "Start the Session Viewer web UI",
	Long: `Start the Riptide Session Viewer on a local HTTP port.

The viewer provides a browser-based UI to browse session history, replay
agent reasoning turn-by-turn, inspect screenshots/GIF/MP4 recordings, and
watch live runs over WebSocket (both standalone and via 'riptide run --serve').

The compiled web UI is embedded directly inside the riptide binary so it runs
from any working directory; when frontend/dist exists on disk in the current
directory, disk assets take precedence for local Vite development.`,
	Example: `  riptide viewer
  riptide viewer --port 9090
  riptide viewer --sessions-dir /var/riptide/sessions
  riptide serve   # alias for 'riptide viewer'`,
	RunE: func(cmd *cobra.Command, _ []string) error {
		port := viper.GetInt("viewer.port")
		if cmd.Flags().Changed("port") {
			port, _ = cmd.Flags().GetInt("port")
		}
		sessionsDir := viper.GetString("sessions.dir")

		addr := fmt.Sprintf(":%d", port)
		useJSON, _ := cmd.Root().PersistentFlags().GetBool("json")

		if useJSON || os.Getenv("RIPTIDE_NO_TUI") != "" {
			info := map[string]any{
				"status":   "starting",
				"address":  addr,
				"sessions": sessionsDir,
			}
			_ = json.NewEncoder(os.Stdout).Encode(info)
		} else {
			fmt.Printf("%s Session Viewer at %s\n",
				stylePass.Render("✓"),
				styleAccent.Render("http://localhost"+addr),
			)
			fmt.Printf("%s\n", muted("  Sessions: "+sessionsDir))
			fmt.Println(muted("  Ctrl+C to stop."))
		}

		return viewer.StartWithConfig(viewer.Config{
			Addr:        addr,
			SessionsDir: sessionsDir,
		})
	},
}

func init() {
	serveCmd.Flags().Int("port", 0, "Port to listen on (default from config/viewer.port)")
}
