// Package render owns the single on-demand browser shared by all plugins.
package render

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"strings"
	"time"
	"unicode/utf8"
	"github.com/ZhenForest/xsbot-core/sdk"

	"github.com/chromedp/chromedp"
)

const (
	browserPath = "/opt/chrome-headless-shell/chrome-headless-shell"
	timeout     = 10 * time.Second
	maxWidth    = 1080
	maxHeight   = 8192
)

// slots bounds admission. The holder of gate exclusively owns the browser
// and its idle timer, including while tearing down a canceled page.
type Manager struct {
	ctx         context.Context
	cancel      context.CancelFunc
	slots, gate chan struct{}
	path        string
	idle        time.Duration
	timer       *time.Timer
	browser     context.Context
	release     func()
}

func New() *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{ctx: ctx, cancel: cancel, path: browserPath, idle: 5 * time.Minute,
		slots: make(chan struct{}, 9), gate: make(chan struct{}, 1)}
}

func (m *Manager) Stop() { m.cancel() }
func (m *Manager) Close() {
	m.Stop()
	m.gate <- struct{}{}
	m.reset()
	<-m.gate
}

func (m *Manager) reset() {
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	if m.browser != nil {
		m.release()
		m.browser = nil
		m.release = nil
	}
}

func (m *Manager) start(ctx context.Context) error {
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(m.path), chromedp.StartTimeout(timeout),
		chromedp.Flag("no-sandbox", false), chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND"),
		chromedp.Flag("no-proxy-server", true), chromedp.Flag("disable-quic", true),
		chromedp.Flag("force-webrtc-ip-handling-policy", "disable_non_proxied_udp"))
	life, kill := context.WithCancel(m.ctx)
	alloc, free := chromedp.NewExecAllocator(life, opts...)
	browser, closeBrowser := chromedp.NewContext(alloc, chromedp.WithErrorf(func(string, ...any) {}))
	m.browser = browser
	m.release = func() { kill(); closeBrowser(); free() }
	// Only startup belongs to this request. Later pages have their own lifetimes.
	stop := context.AfterFunc(ctx, kill)
	err := chromedp.Do(browser)
	stop()
	if err != nil {
		return fault(sdk.Unavailable, "browser unavailable")
	}
	return nil
}

func fault(k sdk.ErrorKind, s string) error {
	return &sdk.Error{Operation: "RenderHTML", Kind: k, Reason: s}
}

func validate(req sdk.RenderRequest) error {
	if req.Width < 1 || !(req.Scale >= 1 && req.Scale <= maxWidth) || !utf8.ValidString(req.HTML) || strings.TrimSpace(req.HTML) == "" {
		return fault(sdk.Invalid, "invalid HTML or dimensions")
	}
	if req.Width > maxWidth || math.Ceil(float64(req.Width)*req.Scale) > maxWidth || len(req.HTML) > 1<<20 || len(req.Assets) > 512 {
		return fault(sdk.TooLarge, "render input exceeds limit")
	}
	remaining := 16 << 20
	for name, body := range req.Assets {
		if !fs.ValidPath(name) || name == "." || len(name) > 512 || strings.ContainsAny(name, "\\?#%:\x00") {
			return fault(sdk.Invalid, "invalid asset path")
		}
		remaining -= len(body)
		if remaining < 0 {
			return fault(sdk.TooLarge, "render assets exceed limit")
		}
	}
	return nil
}

func (m *Manager) Render(ctx context.Context, req sdk.RenderRequest, limit int64) ([]byte, error) {
	if err := validate(req); err != nil {
		return nil, err
	}
	select {
	case m.slots <- struct{}{}:
		defer func() { <-m.slots }()
	default:
		return nil, fault(sdk.Busy, "render queue full")
	}
	select {
	case m.gate <- struct{}{}:
		defer func() { <-m.gate }()
	case <-ctx.Done():
		return nil, contextFault(ctx)
	case <-m.ctx.Done():
		return nil, fault(sdk.ShuttingDown, "renderer stopped")
	}
	if m.ctx.Err() != nil {
		return nil, fault(sdk.ShuttingDown, "renderer stopped")
	}
	if ctx.Err() != nil {
		return nil, contextFault(ctx)
	}
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if m.browser != nil && m.browser.Err() != nil {
		m.reset()
	}
	var data []byte
	var err error
	if m.browser == nil {
		err = m.start(ctx)
	}
	if err == nil {
		data, err = capture(ctx, m.browser, req, limit)
	}
	if m.ctx.Err() != nil || ctx.Err() != nil || err != nil && !sdk.HasKind(err, sdk.TooLarge) {
		m.reset()
		if m.ctx.Err() != nil {
			return nil, fault(sdk.ShuttingDown, "renderer stopped")
		}
		if ctx.Err() != nil {
			return nil, contextFault(ctx)
		}
		if !sdk.HasKind(err, sdk.Unavailable) {
			return nil, fault(sdk.ProtocolFailure, "page rendering failed")
		}
		return nil, err
	}
	// An expired timer may already be waiting on the gate when a new job starts.
	var timer *time.Timer
	timer = time.AfterFunc(m.idle, func() {
		m.gate <- struct{}{}
		if m.timer == timer {
			m.reset()
		}
		<-m.gate
	})
	m.timer = timer
	return data, err
}

func contextFault(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fault(sdk.Timeout, "render deadline exceeded")
	}
	return fault(sdk.Canceled, "render canceled")
}
