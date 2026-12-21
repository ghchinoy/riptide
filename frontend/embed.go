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

// Package frontend embeds the compiled Session Viewer static bundle
// (frontend/dist) so the single riptide binary can serve the web UI from any
// working directory without external files on disk.
package frontend

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var rawDistFS embed.FS

// DistFS returns the embedded frontend/dist filesystem and reports whether a
// compiled SPA entrypoint (index.html) is present inside it.
//
// A tracked placeholder (frontend/dist/.gitkeep) ensures `go build` and
// `go test` always succeed on clean checkouts before `npm run build`; in that
// state DistFS returns (nil, false) so the viewer cleanly falls back to an
// on-disk dist directory or an informative 503 page.
func DistFS() (fs.FS, bool) {
	sub, err := fs.Sub(rawDistFS, "dist")
	if err != nil {
		return nil, false
	}
	info, err := fs.Stat(sub, "index.html")
	if err != nil || info.IsDir() {
		return nil, false
	}
	return sub, true
}
