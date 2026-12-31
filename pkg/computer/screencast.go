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

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

const (
	defaultScreencastQuality = 80
	screencastChannelBuffer  = 32
	screencastAckTimeout     = 2 * time.Second
	screencastStopTimeout    = 3 * time.Second
)

// ScreencastOptions configures native CDP Page.startScreencast capture.
type ScreencastOptions struct {
	MaxWidth      int
	MaxHeight     int
	Quality       int
	EveryNthFrame int
	FFmpegPath    string // Optional override for testing; defaults to exec.LookPath("ffmpeg").
}

// ScreencastRecorder subscribes to Chrome DevTools Protocol
// Page.startScreencast JPEG frames and pipes them into an ffmpeg subprocess to
// produce an H.264 MP4 recording with zero Node/Playwright dependency.
type ScreencastRecorder struct {
	targetCtx  context.Context
	outputPath string
	ffmpegBin  string
	opts       ScreencastOptions

	mu         sync.Mutex
	closed     bool
	framesCh   chan []byte
	writerDone chan struct{}
	writerErr  error

	frameCount   atomic.Int64
	droppedCount atomic.Int64
	started      atomic.Bool
	stopOnce     sync.Once
}

// ScreencastStats summarizes a completed screencast recording.
type ScreencastStats struct {
	Frames  int
	Dropped int
}

// NewScreencastRecorder constructs a recorder that writes MP4 video to outputPath.
func NewScreencastRecorder(outputPath string, opts ScreencastOptions) *ScreencastRecorder {
	if opts.Quality <= 0 || opts.Quality > 100 {
		opts.Quality = defaultScreencastQuality
	}
	if opts.EveryNthFrame <= 0 {
		opts.EveryNthFrame = 1
	}
	if opts.MaxWidth <= 0 {
		opts.MaxWidth = 1280
	}
	if opts.MaxHeight <= 0 {
		opts.MaxHeight = 1024
	}
	return &ScreencastRecorder{
		outputPath: outputPath,
		opts:       opts,
		framesCh:   make(chan []byte, screencastChannelBuffer),
		writerDone: make(chan struct{}),
	}
}

// Start registers the CDP screencast frame listener on targetCtx and invokes
// Page.startScreencast. ffmpeg is spawned lazily on the first received frame so
// empty/aborted runs never leave corrupt 0-byte MP4 files behind.
func (r *ScreencastRecorder) Start(targetCtx context.Context) error {
	if r == nil {
		return nil
	}
	if r.outputPath == "" {
		return errors.New("screencast output path is required")
	}

	ffmpegBin := r.opts.FFmpegPath
	if ffmpegBin == "" {
		var err error
		ffmpegBin, err = exec.LookPath("ffmpeg")
		if err != nil {
			return fmt.Errorf("ffmpeg not found on PATH (required for --video capture): %w", err)
		}
	}
	r.ffmpegBin = ffmpegBin
	r.targetCtx = targetCtx

	if err := chromedp.Listen(targetCtx, r.handleEvent); err != nil {
		return fmt.Errorf("attach screencast listener: %w", err)
	}

	go r.runWriter()
	r.started.Store(true)

	quality := int64(r.opts.Quality)
	params := page.StartScreencastParams{
		Format:        page.StartScreencastFormatJpeg,
		Quality:       &quality,
		MaxWidth:      int64(r.opts.MaxWidth),
		MaxHeight:     int64(r.opts.MaxHeight),
		EveryNthFrame: int64(r.opts.EveryNthFrame),
	}
	startCtx, cancel := context.WithTimeout(targetCtx, 5*time.Second)
	defer cancel()
	if _, err := chromedp.Call(startCtx, page.StartScreencast, params); err != nil {
		// Clean up the writer goroutine if Page.startScreencast failed.
		_, _ = r.Stop()
		return fmt.Errorf("Page.startScreencast failed: %w", err)
	}

	return nil
}

// handleEvent receives CDP events from chromedp.Listen. It returns immediately
// without blocking the CDP reader loop: frame acknowledgements run
// asynchronously and frame bytes are buffered onto framesCh.
func (r *ScreencastRecorder) handleEvent(ev any) {
	frame, ok := ev.(*page.EventScreencastFrame)
	if !ok || frame == nil {
		return
	}

	// Always acknowledge asynchronously so Chrome continues streaming frames
	// without blocking chromedp's event dispatch goroutine.
	sessionID := frame.SessionID
	go r.ackFrame(sessionID)

	if len(frame.Data) == 0 {
		return
	}

	r.mu.Lock()
	if !r.closed {
		select {
		case r.framesCh <- frame.Data:
		default:
			r.droppedCount.Add(1)
		}
	}
	r.mu.Unlock()
}

func (r *ScreencastRecorder) ackFrame(sessionID int64) {
	if r.targetCtx == nil || r.targetCtx.Err() != nil {
		return
	}
	ackCtx, cancel := context.WithTimeout(r.targetCtx, screencastAckTimeout)
	defer cancel()
	_, _ = chromedp.Call(ackCtx, page.ScreencastFrameAck, page.ScreencastFrameAckParams{
		SessionID: sessionID,
	})
}

func (r *ScreencastRecorder) runWriter() {
	defer close(r.writerDone)

	writeErr := writeFramesToFFmpeg(
		r.ffmpegBin,
		"mjpeg",
		r.outputPath,
		r.framesCh,
		&r.frameCount,
	)

	r.mu.Lock()
	r.writerErr = writeErr
	r.mu.Unlock()
}

func writeFramesToFFmpeg(
	ffmpegBin string,
	inputCodec string,
	outputPath string,
	framesCh <-chan []byte,
	frameCount *atomic.Int64,
) error {
	var (
		cmd    *exec.Cmd
		stdin  io.WriteCloser
		stderr bytes.Buffer
	)

	startFFmpeg := func() error {
		cmd = exec.Command(ffmpegBin,
			"-hide_banner",
			"-loglevel", "error",
			"-f", "image2pipe",
			"-vcodec", inputCodec,
			"-use_wallclock_as_timestamps", "1",
			"-i", "-",
			"-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2",
			"-c:v", "libx264",
			"-preset", "veryfast",
			"-crf", "23",
			"-pix_fmt", "yuv420p",
			"-fps_mode", "vfr",
			"-movflags", "+faststart",
			"-y", outputPath,
		)
		cmd.Stderr = &stderr
		var err error
		stdin, err = cmd.StdinPipe()
		if err != nil {
			return fmt.Errorf("ffmpeg stdin pipe: %w", err)
		}
		if err := cmd.Start(); err != nil {
			_ = stdin.Close()
			return fmt.Errorf("start ffmpeg: %w", err)
		}
		return nil
	}

	var writeErr error
	for frame := range framesCh {
		if len(frame) == 0 {
			continue
		}
		if cmd == nil {
			if err := startFFmpeg(); err != nil {
				writeErr = err
				for range framesCh {
				}
				break
			}
		}
		if _, err := stdin.Write(frame); err != nil {
			writeErr = fmt.Errorf("write frame to ffmpeg: %w", err)
			for range framesCh {
			}
			break
		}
		frameCount.Add(1)
	}

	if cmd != nil {
		_ = stdin.Close()
		waitErr := cmd.Wait()
		if writeErr == nil && waitErr != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg != "" {
				writeErr = fmt.Errorf("ffmpeg exited with error: %w (%s)", waitErr, msg)
			} else {
				writeErr = fmt.Errorf("ffmpeg exited with error: %w", waitErr)
			}
		}
	}

	if writeErr != nil {
		_ = os.Remove(outputPath)
	}
	return writeErr
}

// PNGFrameRecorder streams PNG frames (e.g. from external desktop drivers that
// lack native SCStream recording) into ffmpeg image2pipe to produce session.mp4.
type PNGFrameRecorder struct {
	outputPath string
	ffmpegBin  string

	mu         sync.Mutex
	closed     bool
	framesCh   chan []byte
	writerDone chan struct{}
	writerErr  error

	frameCount   atomic.Int64
	droppedCount atomic.Int64
	stopOnce     sync.Once
}

// StartPNGFrameRecorder launches a lazy ffmpeg PNG->H.264 MP4 pipe writer.
func StartPNGFrameRecorder(outputPath string) (*PNGFrameRecorder, error) {
	if outputPath == "" {
		return nil, errors.New("video output path is required")
	}
	ffmpegBin, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, fmt.Errorf("ffmpeg not found on PATH (required for fallback --video capture): %w", err)
	}
	rec := &PNGFrameRecorder{
		outputPath: outputPath,
		ffmpegBin:  ffmpegBin,
		framesCh:   make(chan []byte, screencastChannelBuffer),
		writerDone: make(chan struct{}),
	}
	go func() {
		defer close(rec.writerDone)
		err := writeFramesToFFmpeg(ffmpegBin, "png", outputPath, rec.framesCh, &rec.frameCount)
		rec.mu.Lock()
		rec.writerErr = err
		rec.mu.Unlock()
	}()
	return rec, nil
}

// PushFrame enqueues a PNG screenshot frame without blocking.
func (r *PNGFrameRecorder) PushFrame(pngData []byte) {
	if r == nil || len(pngData) == 0 {
		return
	}
	r.mu.Lock()
	if !r.closed {
		select {
		case r.framesCh <- pngData:
		default:
			r.droppedCount.Add(1)
		}
	}
	r.mu.Unlock()
}

// Stop closes the PNG frame stream and waits for ffmpeg to finalize the MP4.
func (r *PNGFrameRecorder) Stop() (ScreencastStats, error) {
	if r == nil {
		return ScreencastStats{}, nil
	}
	r.stopOnce.Do(func() {
		r.mu.Lock()
		if !r.closed {
			r.closed = true
			close(r.framesCh)
		}
		r.mu.Unlock()
		<-r.writerDone
	})

	r.mu.Lock()
	err := r.writerErr
	r.mu.Unlock()
	stats := ScreencastStats{
		Frames:  int(r.frameCount.Load()),
		Dropped: int(r.droppedCount.Load()),
	}
	if stats.Frames == 0 {
		_ = os.Remove(r.outputPath)
	}
	return stats, err
}

// Stop halts Page.startScreencast, flushes all buffered frames into ffmpeg, and
// waits for the MP4 container to finalize. Safe to call multiple times.
func (r *ScreencastRecorder) Stop() (ScreencastStats, error) {
	if r == nil || !r.started.Load() {
		return ScreencastStats{}, nil
	}

	r.stopOnce.Do(func() {
		if r.targetCtx != nil && r.targetCtx.Err() == nil {
			stopCtx, cancel := context.WithTimeout(r.targetCtx, screencastStopTimeout)
			_, _ = chromedp.Call(stopCtx, page.StopScreencast, cdp.Empty{})
			cancel()
		}

		r.mu.Lock()
		if !r.closed {
			r.closed = true
			close(r.framesCh)
		}
		r.mu.Unlock()

		<-r.writerDone
	})

	r.mu.Lock()
	err := r.writerErr
	r.mu.Unlock()

	stats := ScreencastStats{
		Frames:  int(r.frameCount.Load()),
		Dropped: int(r.droppedCount.Load()),
	}
	if stats.Frames == 0 {
		_ = os.Remove(r.outputPath)
	}
	return stats, err
}
