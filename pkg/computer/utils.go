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
	"context"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

func captureFullPageScreenshot(ctx context.Context, res *[]byte, restoreWidth, restoreHeight int) error {
	metrics, err := chromedp.Call(ctx, page.GetLayoutMetrics, cdp.Empty{})
	if err != nil {
		return err
	}
	if metrics.CSSContentSize == nil {
		return nil
	}
	if restoreWidth <= 0 {
		restoreWidth = DefaultViewportWidth
	}
	if restoreHeight <= 0 {
		restoreHeight = DefaultViewportHeight
	}
	width, height := int64(metrics.CSSContentSize.Width), int64(metrics.CSSContentSize.Height)
	if err := chromedp.Do(ctx, chromedp.EmulateViewport(width, height)); err != nil {
		return err
	}
	buf, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
	_ = chromedp.Do(ctx, chromedp.EmulateViewport(int64(restoreWidth), int64(restoreHeight)))
	if err != nil {
		return err
	}
	*res = buf
	return nil
}
