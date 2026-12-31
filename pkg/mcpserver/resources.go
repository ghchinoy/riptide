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
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	uriTemplateSessionVerification = "riptide://sessions/{id}/verification"
	uriTemplateSessionLog          = "riptide://sessions/{id}/log"
	uriTemplateSessionScreenshot   = "riptide://sessions/{id}/screenshots/{turn}"
)

var sessionTurnDigitsRe = regexp.MustCompile(`^[0-9]+$`)

func (s *Server) registerSessionResources() {
	s.mcp.AddResourceTemplate(&mcp.ResourceTemplate{
		Name:        "session_verification",
		Title:       "Riptide Session Verification",
		Description: "3-layer verification verdict (verification.json: Layer 1 CDP invariants and Layer 3 Then verdicts) for a recorded Riptide session.",
		MIMEType:    "application/json",
		URITemplate: uriTemplateSessionVerification,
	}, s.handleSessionVerificationResource)

	s.mcp.AddResourceTemplate(&mcp.ResourceTemplate{
		Name:        "session_log",
		Title:       "Riptide Session Log",
		Description: "Recorded session.log transcript for a Riptide session.",
		MIMEType:    "text/plain",
		URITemplate: uriTemplateSessionLog,
	}, s.handleSessionLogResource)

	s.mcp.AddResourceTemplate(&mcp.ResourceTemplate{
		Name:        "session_screenshot",
		Title:       "Riptide Turn Screenshot",
		Description: "PNG screenshot captured for a specific turn of a recorded Riptide session.",
		MIMEType:    "image/png",
		URITemplate: uriTemplateSessionScreenshot,
	}, s.handleSessionScreenshotResource)
}

func (s *Server) handleSessionVerificationResource(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	uri := req.Params.URI
	sessionID, err := parseSessionResourcePath(uri, "verification")
	if err != nil {
		return nil, err
	}
	target, err := s.resolveSafeSessionArtifact(sessionID, "verification.json")
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, mcp.ResourceNotFoundError(uri)
		}
		return nil, fmt.Errorf("read session verification: %w", err)
	}
	return &mcp.ReadResourceResult{
		Contents: []*mcp.ResourceContents{{
			URI:      uri,
			MIMEType: "application/json",
			Text:     string(raw),
		}},
	}, nil
}

func (s *Server) handleSessionLogResource(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	uri := req.Params.URI
	sessionID, err := parseSessionResourcePath(uri, "log")
	if err != nil {
		return nil, err
	}
	target, err := s.resolveSafeSessionArtifact(sessionID, "session.log")
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, mcp.ResourceNotFoundError(uri)
		}
		return nil, fmt.Errorf("read session log: %w", err)
	}
	return &mcp.ReadResourceResult{
		Contents: []*mcp.ResourceContents{{
			URI:      uri,
			MIMEType: "text/plain",
			Text:     string(raw),
		}},
	}, nil
}

func (s *Server) handleSessionScreenshotResource(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	uri := req.Params.URI
	sessionID, turn, err := parseSessionScreenshotURI(uri)
	if err != nil {
		return nil, err
	}
	candidates := []string{
		filepath.Join("screenshots", fmt.Sprintf("turn_%s_post.png", turn)),
		filepath.Join("screenshots", fmt.Sprintf("turn_%s.png", turn)),
	}
	var raw []byte
	var found bool
	for _, rel := range candidates {
		target, resolveErr := s.resolveSafeSessionArtifact(sessionID, rel)
		if resolveErr != nil {
			return nil, resolveErr
		}
		data, readErr := os.ReadFile(target)
		if readErr == nil {
			raw = data
			found = true
			break
		}
		if !errors.Is(readErr, os.ErrNotExist) {
			return nil, fmt.Errorf("read session screenshot: %w", readErr)
		}
	}
	if !found {
		return nil, mcp.ResourceNotFoundError(uri)
	}
	return &mcp.ReadResourceResult{
		Contents: []*mcp.ResourceContents{{
			URI:      uri,
			MIMEType: "image/png",
			Blob:     raw,
		}},
	}, nil
}

func parseSessionResourcePath(rawURI, expectedLeaf string) (string, error) {
	u, err := url.Parse(rawURI)
	if err != nil || u.Scheme != "riptide" || u.Host != "sessions" {
		return "", fmt.Errorf("invalid riptide session resource URI %q", rawURI)
	}
	if strings.Contains(rawURI, "..") || strings.Contains(u.RawPath, "%2f") || strings.Contains(u.RawPath, "%2F") || strings.Contains(u.RawPath, "%5c") || strings.Contains(u.RawPath, "%5C") {
		return "", fmt.Errorf("invalid session ID in URI %q", rawURI)
	}
	parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if len(parts) != 2 || parts[1] != expectedLeaf {
		return "", fmt.Errorf("unexpected resource path in URI %q", rawURI)
	}
	if err := validateSessionIDSegment(parts[0]); err != nil {
		return "", err
	}
	return parts[0], nil
}

func parseSessionScreenshotURI(rawURI string) (string, string, error) {
	u, err := url.Parse(rawURI)
	if err != nil || u.Scheme != "riptide" || u.Host != "sessions" {
		return "", "", fmt.Errorf("invalid riptide session screenshot URI %q", rawURI)
	}
	if strings.Contains(rawURI, "..") || strings.Contains(u.RawPath, "%2f") || strings.Contains(u.RawPath, "%2F") || strings.Contains(u.RawPath, "%5c") || strings.Contains(u.RawPath, "%5C") {
		return "", "", fmt.Errorf("invalid path in URI %q", rawURI)
	}
	parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if len(parts) != 3 || parts[1] != "screenshots" {
		return "", "", fmt.Errorf("unexpected screenshot path in URI %q", rawURI)
	}
	if err := validateSessionIDSegment(parts[0]); err != nil {
		return "", "", err
	}
	turn := parts[2]
	if !sessionTurnDigitsRe.MatchString(turn) {
		return "", "", fmt.Errorf("invalid screenshot turn %q (must be digits)", turn)
	}
	return parts[0], turn, nil
}

func validateSessionIDSegment(id string) error {
	if id == "" || id == "." || id == ".." {
		return fmt.Errorf("invalid session_id %q", id)
	}
	if strings.ContainsAny(id, "/\\\x00") || strings.Contains(id, "..") || filepath.Clean(id) != id {
		return fmt.Errorf("invalid session_id %q (path traversal rejected)", id)
	}
	return nil
}

func (s *Server) resolveSafeSessionArtifact(sessionID, relPath string) (string, error) {
	if err := validateSessionIDSegment(sessionID); err != nil {
		return "", err
	}
	baseAbs, err := filepath.Abs(s.cfg.SessionsDir)
	if err != nil {
		return "", fmt.Errorf("resolve sessions_dir: %w", err)
	}
	targetAbs, err := filepath.Abs(filepath.Join(baseAbs, sessionID, relPath))
	if err != nil {
		return "", fmt.Errorf("resolve artifact path: %w", err)
	}
	prefix := baseAbs + string(os.PathSeparator)
	if !strings.HasPrefix(targetAbs, prefix) {
		return "", fmt.Errorf("artifact path escapes sessions_dir")
	}
	return targetAbs, nil
}
