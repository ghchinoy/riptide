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

package computer

// EventType defines the type of event occurring in the computer loop.
type EventType string

const (
	EventStatus        EventType = "status"
	EventLog           EventType = "log"
	EventError         EventType = "error"
	EventScreen        EventType = "screen"
	EventAction        EventType = "action"
	EventSafety        EventType = "safety"
	EventThinking      EventType = "thinking"
	EventRaw           EventType = "raw"
	EventHallucination EventType = "hallucination"
	// EventPromptInjection is emitted when Gemini 3.5 Flash's built-in
	// prompt injection detection identifies malicious page content attempting
	// to hijack the agent's instructions. The session is terminated automatically.
	EventPromptInjection EventType = "prompt_injection"
	// EventLoop is emitted when the thrash/loop detector fires: the same
	// (action, url) pair has repeated 3+ consecutive times. A synthetic
	// correction is injected into history to break the cycle.
	EventLoop EventType = "loop"
	// EventWebMCP is emitted for WebMCP tool discovery, execution,
	// consequential confirmation gates, and untrusted-content tagging.
	EventWebMCP EventType = "webmcp"
	// EventInvariant is emitted for Layer 1 continuous CDP invariant violations
	// detected during a turn and for the finalized invariant summary.
	EventInvariant EventType = "invariant"
	// EventVerification is emitted for Layer 3 read-only Then verification
	// reports at the end of a session.
	EventVerification EventType = "verification"
)

// Event represents a single update from the computer loop.
type Event struct {
	Type      EventType
	Message   string
	Data      any // Flexible payload (e.g. error, struct, byte slice)
	Timestamp int64
}

// Observer is a function that receives events.
type Observer func(Event)

// SafetyHandler is a function that handles safety decisions.
// It returns true to proceed, false to terminate.
type SafetyHandler func(explanation string) bool
