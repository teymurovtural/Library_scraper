package downloader

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"library_scraper/internal/config"
	"library_scraper/internal/domain"

	"github.com/playwright-community/playwright-go"
)

const (
	workers        = 3
	maxRestarts    = 0
	maxRetries     = 0
	restartBackoff = 5 * time.Second
	tabOpenDelay   = 1 * time.Second // saytı throttle etməmək üçün
)

func Run(
	pw *playwright.Playwright,
	headless bool,
	chromiumPath *string,
	books []domain.BookURL,
	siteCfg config.DownloaderSiteConfig,
	downloadDir string,
) []domain.DownloadResult {

	if err := os.MkdirAll(downloadDir, 0755); err != nil {
		slog.Error("downloader: qovluq yaradılmadı", "dir", downloadDir, "error", err)
		return nil
	}

	results := make([]domain.DownloadResult, len(books))
	pending := make([]int, len(books))
	for i := range books {
		pending[i] = i
	}

	for attempt := 0; attempt <= maxRestarts && len(pending) > 0; attempt++ {
		if attempt > 0 {
			slog.Warn("downloader: browser yenidən başladılır", "cəhd", attempt, "qalan", len(pending))
			time.Sleep(restartBackoff)
		}

		browser, browserCtx, err := launchBrowser(pw, headless, chromiumPath)
		if err != nil {
			slog.Error("downloader: browser açılmadı", "error", err)
			if attempt == maxRestarts {
				for _, idx := range pending {
					results[idx] = domain.DownloadResult{BookURL: books[idx], Err: fmt.Errorf("browser açılmadı: %w", err)}
				}
				pending = nil
			}
			continue
		}

		// init_url varsa — əvvəlcə o URL-ə get, session cookie al
		if siteCfg.InitURL != "" {
			initPage, err := browserCtx.NewPage()
			if err == nil {
				slog.Info("downloader: session başladılır", "url", siteCfg.InitURL)
				t := float64(30000)
				_, _ = initPage.Goto(siteCfg.InitURL, playwright.PageGotoOptions{
					WaitUntil: playwright.WaitUntilStateLoad,
					Timeout:   &t,
				})
				time.Sleep(1 * time.Second)
				initPage.Close()
				slog.Info("downloader: session cookie alındı")
			}
		}

		nextPending := runSession(browserCtx, books, pending, siteCfg, downloadDir, results)
		browserCtx.Close()
		browser.Close()
		pending = nextPending
	}

	for _, idx := range pending {
		if results[idx].Err == nil && results[idx].FilePath == "" {
			results[idx] = domain.DownloadResult{BookURL: books[idx], Err: fmt.Errorf("browser dəfələrlə çökdü")}
		}
	}

	return results
}

func launchBrowser(pw *playwright.Playwright, headless bool, chromiumPath *string) (playwright.Browser, playwright.BrowserContext, error) {
	launchOpts := playwright.BrowserTypeLaunchOptions{
		Headless: playwright.Bool(headless),
		Args: []string{
			"--disable-dev-shm-usage",
			"--disable-gpu",
			"--disable-extensions",
		},
	}
	if chromiumPath != nil {
		launchOpts.ExecutablePath = chromiumPath
	}

	browser, err := pw.Chromium.Launch(launchOpts)
	if err != nil {
		return nil, nil, fmt.Errorf("browser açılmadı: %w", err)
	}

	browserCtx, err := browser.NewContext(playwright.BrowserNewContextOptions{
		AcceptDownloads: playwright.Bool(true),
		UserAgent:       playwright.String("Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"),
	})
	if err != nil {
		browser.Close()
		return nil, nil, fmt.Errorf("context yaradılmadı: %w", err)
	}

	return browser, browserCtx, nil
}

func runSession(
	browserCtx playwright.BrowserContext,
	books []domain.BookURL,
	pending []int,
	siteCfg config.DownloaderSiteConfig,
	downloadDir string,
	results []domain.DownloadResult,
) []int {
	var dead int32
	var mu sync.Mutex
	var stillPending []int
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup

	for _, idx := range pending {
		if atomic.LoadInt32(&dead) == 1 {
			mu.Lock()
			stillPending = append(stillPending, idx)
			mu.Unlock()
			continue
		}

		wg.Add(1)
		sem <- struct{}{}
		time.Sleep(tabOpenDelay)

		go func(idx int) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				if r := recover(); r != nil {
					slog.Error("downloader: panic", "url", books[idx].URL, "panic", r)
					results[idx] = domain.DownloadResult{BookURL: books[idx], Err: fmt.Errorf("panic: %v", r)}
				}
			}()

			if atomic.LoadInt32(&dead) == 1 {
				mu.Lock()
				stillPending = append(stillPending, idx)
				mu.Unlock()
				return
			}

			b := books[idx]
			var result domain.DownloadResult

			for try := 0; try <= maxRetries; try++ {
				result = downloadBook(browserCtx, b, siteCfg, downloadDir)
				if result.Err == nil || isContextDead(result.Err) {
					break
				}
				if try < maxRetries {
					slog.Warn("downloader: cəhd uğursuz, təkrarlanır", "url", b.URL, "try", try+1, "error", result.Err)
					time.Sleep(3 * time.Second)
				}
			}

			if result.Err != nil && isContextDead(result.Err) {
				slog.Error("downloader: browser çökdü", "url", b.URL)
				atomic.StoreInt32(&dead, 1)
				mu.Lock()
				stillPending = append(stillPending, idx)
				mu.Unlock()
				return
			}

			results[idx] = result

			if result.Err != nil {
				slog.Error("downloader: uğursuz", "url", b.URL, "error", result.Err)
			} else {
				slog.Info("downloader: yükləndi", "file", result.FilePath)
			}
		}(idx)
	}

	wg.Wait()
	return stillPending
}

// downloadBook — kitab səhifəsinə gedir, scroll edib download düyməsini tapır,
// düyməyə klik edir və ExpectDownload ilə faylı tutur.
//
// KİTABYURDU.ORG ÜÇÜN QEYD:
// - href: /index.php?do=download&id=XXX
// - Sayt redirect edir, birbaşa navigate etmək download-u başlatmır
// - Həll: eyni səhifədə ExpectDownload + Click
func downloadBook(
	browserCtx playwright.BrowserContext,
	book domain.BookURL,
	cfg config.DownloaderSiteConfig,
	downloadDir string,
) domain.DownloadResult {
	page, err := browserCtx.NewPage()
	if err != nil {
		return domain.DownloadResult{BookURL: book, Err: fmt.Errorf("tab açılmadı: %w", err)}
	}
	defer page.Close()

	timeout := cfg.ActionTimeoutMs
	if timeout <= 0 {
		timeout = 60000
	}

	// Kitab səhifəsinə get
	if _, err := page.Goto(book.URL, playwright.PageGotoOptions{
		WaitUntil: playwright.WaitUntilStateLoad,
		Timeout:   playwright.Float(timeout),
	}); err != nil {
		return domain.DownloadResult{BookURL: book, Err: fmt.Errorf("səhifə açılmadı: %w", err)}
	}

	// Pre-hooks
	for _, h := range cfg.PreHooks {
		runHook(page, h, timeout)
	}

	if cfg.DownloadSelector == "" {
		return domain.DownloadResult{BookURL: book, Err: fmt.Errorf("download_selector təyin edilməyib")}
	}

	// Scroll edib download düyməsini tap və klik et
	if cfg.Scroll.Enabled {
		dl, err := scrollFindAndClick(page, cfg.DownloadSelector, cfg.Scroll, timeout)
		if err != nil {
			return domain.DownloadResult{BookURL: book, Err: err}
		}
		return saveDownload(dl, book, downloadDir)
	}

	// Scroll disabled olduqda köhnə davranış
	dlLoc := page.Locator(cfg.DownloadSelector).First()
	if err := dlLoc.WaitFor(playwright.LocatorWaitForOptions{
		State:   playwright.WaitForSelectorStateVisible,
		Timeout: playwright.Float(5000),
	}); err != nil {
		return domain.DownloadResult{BookURL: book, Err: fmt.Errorf("download düyməsi tapılmadı: %w", err)}
	}
	slog.Info("downloader: düyməyə klik edilir", "book", book.URL)
	dl, err := page.ExpectDownload(func() error {
		return dlLoc.Click(playwright.LocatorClickOptions{Timeout: playwright.Float(timeout)})
	}, playwright.PageExpectDownloadOptions{Timeout: playwright.Float(120000)})
	if err != nil {
		return domain.DownloadResult{BookURL: book, Err: fmt.Errorf("download başlamadı: %w", err)}
	}
	return saveDownload(dl, book, downloadDir)
}

// scrollFindAndClick — elementi tapır, JS .click() ilə klik edir.
// JS click() həm real klik kimi işləyir həm də event listener-ları tetikləyir.
func scrollFindAndClick(page playwright.Page, selector string, scroll config.ScrollConfig, timeout float64) (playwright.Download, error) {
	delayMs := scroll.StepDelayMs
	if delayMs <= 0 {
		delayMs = 400
	}
	steps := scroll.Steps
	if steps <= 0 {
		steps = 12
	}

	isInViewport := func() bool {
		val, err := page.Evaluate(fmt.Sprintf(`() => {
			const el = document.querySelector(%q);
			if (!el) return false;
			const r = el.getBoundingClientRect();
			return r.top >= -50 && r.bottom <= window.innerHeight + 50 && r.width > 0;
		}`, selector))
		return err == nil && val == true
	}

	for i := 0; i <= steps; i++ {
		if i > 0 {
			_, _ = page.Evaluate(`() => window.scrollBy(0, window.innerHeight / 2)`)
			time.Sleep(time.Duration(delayMs) * time.Millisecond)
		}

		if !isInViewport() {
			continue
		}

		slog.Info("downloader: element tapıldı, JS click edilir", "step", i)

		// JS .click() ilə klik et + ExpectDownload ilə tut
		dl, err := page.ExpectDownload(func() error {
			_, err := page.Evaluate(fmt.Sprintf(`() => {
				const el = document.querySelector(%q);
				if (el) el.click();
			}`, selector))
			return err
		}, playwright.PageExpectDownloadOptions{
			Timeout: playwright.Float(30000),
		})
		if err != nil {
			// JS click işləmədisə Playwright click cəhd et
			slog.Warn("downloader: JS click uğursuz, Playwright click cəhd edilir", "error", err)
			loc := page.Locator(selector).First()
			dl2, err2 := page.ExpectDownload(func() error {
				return loc.Click(playwright.LocatorClickOptions{Timeout: playwright.Float(timeout)})
			}, playwright.PageExpectDownloadOptions{Timeout: playwright.Float(120000)})
			if err2 != nil {
				return nil, fmt.Errorf("download başlamadı: %w", err2)
			}
			return dl2, nil
		}
		return dl, nil
	}

	return nil, fmt.Errorf("download düyməsi tapılmadı")
}

func saveDownload(dl playwright.Download, book domain.BookURL, downloadDir string) domain.DownloadResult {
	name := dl.SuggestedFilename()
	if name == "" {
		name = fmt.Sprintf("book_%d.pdf", time.Now().UnixMilli())
	}
	destPath := filepath.Join(downloadDir, sanitizeFilename(name))

	if err := dl.SaveAs(destPath); err != nil {
		return domain.DownloadResult{BookURL: book, Err: fmt.Errorf("fayl saxlanmadı: %w", err)}
	}
	return domain.DownloadResult{BookURL: book, FilePath: destPath}
}

func runHook(page playwright.Page, h config.Hook, timeout float64) {
	switch h.Type {
	case "wait_attached":
		sel := h.Selector
		if sel == "" {
			sel = "body"
		}
		if _, err := page.WaitForSelector(sel, playwright.PageWaitForSelectorOptions{
			Timeout: playwright.Float(timeout),
		}); err != nil {
			slog.Warn("hook: wait_attached uğursuz", "selector", sel, "error", err)
		}
	case "sleep":
		time.Sleep(time.Duration(h.Millis) * time.Millisecond)
	case "click_if_visible":
		loc := page.Locator(h.Selector).First()
		visible, _ := loc.IsVisible()
		if visible {
			_ = loc.Click(playwright.LocatorClickOptions{Timeout: playwright.Float(timeout)})
		}
	case "inject_css":
		if _, err := page.AddStyleTag(playwright.PageAddStyleTagOptions{Content: playwright.String(h.CSS)}); err != nil {
			slog.Warn("hook: inject_css uğursuz", "error", err)
		}
	case "eval_js":
		if _, err := page.Evaluate(h.JS); err != nil {
			slog.Warn("hook: eval_js uğursuz", "error", err)
		}
	}
}

func sanitizeFilename(name string) string {
	r := strings.NewReplacer(
		"/", "_", "\\", "_", ":", "_", "*", "_",
		"?", "_", "\"", "_", "<", "_", ">", "_", "|", "_",
	)
	result := strings.TrimSpace(r.Replace(name))
	if result == "" {
		result = fmt.Sprintf("book_%d.pdf", time.Now().UnixMilli())
	}
	return result
}

func isContextDead(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "Target closed") ||
		strings.Contains(msg, "target closed") ||
		strings.Contains(msg, "Browser has been closed") ||
		strings.Contains(msg, "Connection closed") ||
		strings.Contains(msg, "context canceled")
}
