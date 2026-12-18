package render

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"math"
	"mime"
	"net/url"
	"path"
	"strings"
	"github.com/ZhenForest/xsbot-core/sdk"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

const origin = "https://render.invalid/"
const policy = "default-src 'none'; base-uri 'none'; form-action 'none'; sandbox allow-scripts allow-same-origin; " +
	"script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'none'; worker-src 'none'"

// The page is never served over a socket. Every request is fulfilled from
// this call's inputs or rejected. No fallback to the network or filesystem.
func serve(ctx context.Context, event fetch.EventRequestPaused, req sdk.RenderRequest) error {
	raw := event.Request.URL
	var body []byte
	var typ string
	if raw == origin && event.ResourceType == network.ResourceTypeDocument {
		body = []byte(req.HTML)
		typ = "text/html; charset=utf-8"
	} else if name, ok := strings.CutPrefix(raw, origin); ok && event.ResourceType != network.ResourceTypeDocument {
		if key, err := url.PathUnescape(name); err == nil {
			if data, exists := req.Assets[key]; exists {
				body = data
				typ = mime.TypeByExtension(path.Ext(key))
				if typ == "" {
					typ = "application/octet-stream"
				}
			}
		}
	}
	if typ == "" || event.Request.Method != "GET" {
		_, err := chromedp.Call(ctx, fetch.FailRequest, fetch.FailRequestParams{RequestID: event.RequestID, ErrorReason: network.ErrorReasonBlockedByClient})
		return err
	}
	_, err := chromedp.Call(ctx, fetch.FulfillRequest, fetch.FulfillRequestParams{
		RequestID: event.RequestID, ResponseCode: 200, Body: body,
		ResponseHeaders: []*fetch.HeaderEntry{
			{Name: "Content-Type", Value: typ}, {Name: "Content-Security-Policy", Value: policy},
			{Name: "Cache-Control", Value: "no-store"}, {Name: "X-Content-Type-Options", Value: "nosniff"},
		},
	})
	return err
}

const measure = `(async () => {
  if (await window.xsbotReady === false) throw Error("template failed")
  if ([...document.querySelectorAll('link[rel="stylesheet"]')].some(link => !link.sheet)) throw Error("missing stylesheet")
  document.body.offsetHeight
  await document.fonts.ready
  if ([...document.fonts].some(font => font.status === "error")) throw Error("missing font")
  if (location.href !== "https://render.invalid/") throw Error("unexpected navigation")
  return [document.documentElement.scrollWidth, document.documentElement.scrollHeight]
})()`

func capture(job, browser context.Context, req sdk.RenderRequest, limit int64) ([]byte, error) {
	tab, closeTab := chromedp.NewContext(browser, chromedp.WithNewBrowserContext())
	defer closeTab()
	ctx, cancel := context.WithCancel(tab)
	defer cancel()
	stop := context.AfterFunc(job, cancel)
	defer stop()
	_, err := chromedp.Call(ctx, emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{
		Width: int64(req.Width), Height: 1, DeviceScaleFactor: req.Scale,
	})
	if err != nil {
		return nil, err
	}
	events := chromedp.Events(ctx, fetch.RequestPaused)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ev, e := range events {
			if e != nil || serve(ctx, ev, req) != nil {
				cancel()
				return
			}
		}
	}()
	defer func() { cancel(); <-done }()
	if _, err = chromedp.Call(ctx, fetch.Enable, fetch.EnableParams{}); err != nil {
		return nil, err
	}
	if err = chromedp.Do(ctx, chromedp.Navigate(origin)); err != nil {
		return nil, err
	}
	size, err := chromedp.Run(ctx, chromedp.Evaluate[[]int](measure, chromedp.EvalAwaitPromise))
	if err != nil {
		return nil, err
	}
	if len(size) != 2 || size[1] < 1 {
		return nil, errors.New("empty page")
	}
	if size[0] > req.Width || math.Ceil(float64(size[1])*req.Scale) > maxHeight {
		return nil, fault(sdk.TooLarge, "page exceeds screenshot dimensions")
	}
	shot, err := chromedp.Call(ctx, page.CaptureScreenshot, page.CaptureScreenshotParams{
		CaptureBeyondViewport: new(true),
		Clip:                  &page.Viewport{Width: float64(req.Width), Height: float64(size[1]), Scale: 1},
	})
	if err != nil {
		return nil, err
	}
	if int64(len(shot.Data)) > limit {
		return nil, fault(sdk.TooLarge, "PNG exceeds media limit")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(shot.Data))
	if err != nil {
		return nil, err
	}
	if cfg.Width > maxWidth || cfg.Height > maxHeight {
		return nil, fault(sdk.TooLarge, "PNG exceeds screenshot dimensions")
	}
	return shot.Data, nil
}
