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

package main

import (
	"flag"
	"fmt"
	"log"

	"github.com/ghchinoy/riptide/pkg/viewer"
)

func main() {
	port := flag.Int("port", 8083, "Port to listen on")
	sessionsDir := flag.String("sessions-dir", "", "Directory containing recorded sessions (default: ./sessions)")
	flag.Parse()

	if err := viewer.StartWithConfig(viewer.Config{
		Addr:        fmt.Sprintf(":%d", *port),
		SessionsDir: *sessionsDir,
	}); err != nil {
		log.Fatalf("Session viewer failed: %v", err)
	}
}
