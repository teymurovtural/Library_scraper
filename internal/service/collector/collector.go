package collector

import (
	"log/slog"
	"strings"
	"sync"
	"time"

	"library_scraper/internal/config"
	"library_scraper/internal/domain"

	"github.com/playwright-community/playwright-go"
)

func Run(
	pw *playwright.Playwright,
	headless bool,
	chromiumPath *string,
	site config.SiteEntry,
	siteCfg config.DownloaderSiteConfig,
	category string,
) []domain.BookURL {

	launchOpts := playwright.BrowserTypeLaunchOptions{
		Headless: playwright.Bool(headless),
	}
	if chromiumPath != nil {
		launchOpts.ExecutablePath = chromiumPath
	}

	var categoryURLs []string

	if category != "" {
		catURL := strings.TrimRight(siteCfg.Prefix, "/") + "/kitab/" + category
		categoryURLs = []string{catURL}
		slog.Info("collector: birbaşa kateqoriya", "url", catURL)
	} else {
		browser, err := pw.Chromium.Launch(launchOpts)
		if err != nil {
			slog.Error("collector: browser açılmadı", "error", err)
			return nil
		}
		browserCtx, err := browser.NewContext()
		if err != nil {
			browser.Close()
			slog.Error("collector: context yaradılmadı", "error", err)
			return nil
		}
		categoryURLs = collectCategoryURLs(browserCtx, site, siteCfg)
		browserCtx.Close()
		browser.Close()
	}

	if len(categoryURLs) == 0 {
		slog.Warn("collector: kateqoriya tapılmadı", "site", site.Name)
		return nil
	}
	slog.Info("collector: kateqoriyalar", "count", len(categoryURLs))

	sem := make(chan struct{}, 2)
	var mu sync.Mutex
	var wg sync.WaitGroup
	var allBooks []domain.BookURL

	for _, catURL := range categoryURLs {
		wg.Add(1)
		sem <- struct{}{}
		time.Sleep(500 * time.Millisecond)

		go func(cURL string) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				if r := recover(); r != nil {
					slog.Error("collector: panic", "url", cURL, "panic", r)
				}
			}()

			books := collectCategoryWithRetry(pw, launchOpts, cURL, siteCfg)
			slog.Info("collector: kateqoriya tamamlandı", "url", cURL, "books", len(books))

			mu.Lock()
			allBooks = append(allBooks, books...)
			mu.Unlock()
		}(catURL)
	}

	wg.Wait()
	return deduplicate(allBooks)
}

func collectCategoryWithRetry(
	pw *playwright.Playwright,
	launchOpts playwright.BrowserTypeLaunchOptions,
	categoryURL string,
	siteCfg config.DownloaderSiteConfig,
) []domain.BookURL {
	const maxAttempts = 3
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if attempt > 1 {
			slog.Warn("collector: yenidən cəhd", "url", categoryURL, "attempt", attempt)
			time.Sleep(5 * time.Second)
		}
		books, crashed := runCategoryInBrowser(pw, launchOpts, categoryURL, siteCfg)
		if !crashed {
			return books
		}
		slog.Error("collector: crash", "url", categoryURL, "attempt", attempt)
	}
	slog.Error("collector: bütün cəhdlər uğursuz", "url", categoryURL)
	return nil
}

func runCategoryInBrowser(
	pw *playwright.Playwright,
	launchOpts playwright.BrowserTypeLaunchOptions,
	categoryURL string,
	siteCfg config.DownloaderSiteConfig,
) ([]domain.BookURL, bool) {
	browser, err := pw.Chromium.Launch(launchOpts)
	if err != nil {
		slog.Error("collector: browser açılmadı", "url", categoryURL, "error", err)
		return nil, true
	}
	defer func() {
		if err := browser.Close(); err != nil {
			slog.Warn("collector: browser bağlanarkən xəta", "error", err)
		}
	}()

	browserCtx, err := browser.NewContext()
	if err != nil {
		slog.Error("collector: context yaradılmadı", "url", categoryURL, "error", err)
		return nil, true
	}
	defer browserCtx.Close()

	books := collectAllPagesInCategory(browserCtx, categoryURL, siteCfg)
	return books, false
}

// normalizeURL — trailing slash-i silir ki eyni səhifə iki dəfə ziyarət edilməsin.
// /kitab/biologiya və /kitab/biologiya/ eyni səhifədir.
func normalizeURL(u string) string {
	return strings.TrimRight(u, "/")
}

func collectAllPagesInCategory(
	browserCtx playwright.BrowserContext,
	categoryURL string,
	siteCfg config.DownloaderSiteConfig,
) []domain.BookURL {

	page, err := browserCtx.NewPage()
	if err != nil {
		slog.Error("collector: tab açılmadı", "url", categoryURL, "error", err)
		return nil
	}
	defer page.Close()

	var allBooks []domain.BookURL
	visitedPages := make(map[string]bool)
	currentURL := categoryURL

	for {
		normCurrent := normalizeURL(currentURL)
		if visitedPages[normCurrent] {
			slog.Info("collector: artıq ziyarət edilib, dayanır", "url", currentURL)
			break
		}
		if siteCfg.Pagination.MaxPages > 0 && len(visitedPages) >= siteCfg.Pagination.MaxPages {
			slog.Info("collector: max_pages limitinə çatıldı", "pages", len(visitedPages))
			break
		}
		visitedPages[normCurrent] = true

		gotoTimeout := float64(30000)
		if _, err := page.Goto(currentURL, playwright.PageGotoOptions{
			WaitUntil: playwright.WaitUntilStateCommit,
			Timeout:   &gotoTimeout,
		}); err != nil {
			if isPageCrashed(err) {
				slog.Error("collector: page crash", "url", currentURL, "error", err)
				return allBooks
			}
			slog.Error("collector: səhifə açılmadı", "url", currentURL, "error", err)
			break
		}

		for _, h := range siteCfg.PreHooks {
			if isPageCrashed(checkPageAlive(page)) {
				return allBooks
			}
			runHook(page, h, siteCfg.ActionTimeoutMs)
		}

		books := collectBooksFromPage(page, currentURL, siteCfg)
		slog.Info("collector: səhifə", "url", currentURL, "books", len(books), "page_no", len(visitedPages))
		allBooks = append(allBooks, books...)

		if siteCfg.Pagination.PageLinkSelector == "" {
			break
		}

		if _, err := page.Evaluate(`() => window.scrollTo(0, document.body.scrollHeight)`); err != nil {
			if isPageCrashed(err) {
				return allBooks
			}
		}

		nextURL := findNextPageURL(page, visitedPages, siteCfg)
		if nextURL == "" {
			slog.Info("collector: son səhifə", "url", currentURL)
			break
		}

		slog.Info("collector: növbəti səhifə", "to", nextURL)
		currentURL = nextURL
	}

	return allBooks
}

func isPageCrashed(err error) bool {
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

func checkPageAlive(page playwright.Page) error {
	_, err := page.Title()
	return err
}

// findNextPageURL — ziyarət edilməmiş növbəti səhifəni tapır.
// Normalize edilmiş URL ilə müqayisə edir.
func findNextPageURL(page playwright.Page, visitedPages map[string]bool, siteCfg config.DownloaderSiteConfig) string {
	locs, err := page.Locator(siteCfg.Pagination.PageLinkSelector).All()
	if err != nil || len(locs) == 0 {
		return ""
	}
	for _, loc := range locs {
		href, err := loc.GetAttribute("href", playwright.LocatorGetAttributeOptions{
			Timeout: playwright.Float(3000),
		})
		if err != nil || strings.TrimSpace(href) == "" {
			continue
		}
		if strings.HasPrefix(href, "/") {
			href = siteCfg.Prefix + href
		}
		if !visitedPages[normalizeURL(href)] {
			return href
		}
	}
	return ""
}

func collectCategoryURLs(
	browserCtx playwright.BrowserContext,
	site config.SiteEntry,
	siteCfg config.DownloaderSiteConfig,
) []string {
	if siteCfg.CategoryLinkSelector == "" {
		return []string{site.URL}
	}

	page, err := browserCtx.NewPage()
	if err != nil {
		slog.Error("collector: kateqoriya tab açılmadı", "error", err)
		return nil
	}
	defer page.Close()

	timeout := float64(30000)
	if _, err := page.Goto(site.URL, playwright.PageGotoOptions{
		WaitUntil: playwright.WaitUntilStateLoad,
		Timeout:   &timeout,
	}); err != nil {
		slog.Error("collector: ana səhifə açılmadı", "url", site.URL, "error", err)
		return nil
	}

	if _, err := page.Evaluate(`() => {
		const menu = document.querySelector('li.dropdown.nav3 ul.dropdown-menu');
		if (menu) {
			menu.style.display = 'block';
			menu.style.opacity = '1';
			menu.style.visibility = 'visible';
		}
	}`); err != nil {
		slog.Warn("collector: dropdown JS ilə açılmadı", "error", err)
	}

	if err := page.Locator("li.dropdown.nav3 ul.dropdown-menu li a").First().WaitFor(playwright.LocatorWaitForOptions{
		State:   playwright.WaitForSelectorStateAttached,
		Timeout: playwright.Float(10000),
	}); err != nil {
		slog.Warn("collector: dropdown linklər gözlənmədi", "error", err)
	}

	locs, err := page.Locator(siteCfg.CategoryLinkSelector).All()
	if err != nil {
		slog.Error("collector: kateqoriya linklər alınmadı", "error", err)
		return nil
	}

	seen := make(map[string]bool)
	var urls []string
	for _, loc := range locs {
		href, err := loc.GetAttribute("href", playwright.LocatorGetAttributeOptions{
			Timeout: playwright.Float(5000),
		})
		if err != nil || strings.TrimSpace(href) == "" {
			continue
		}
		if strings.HasPrefix(href, "/") {
			href = siteCfg.Prefix + href
		}
		if seen[href] {
			continue
		}
		seen[href] = true
		urls = append(urls, href)
	}
	return urls
}

func collectBooksFromPage(page playwright.Page, pageURL string, cfg config.DownloaderSiteConfig) []domain.BookURL {
	if cfg.BookLinkSelector == "" {
		return nil
	}

	timeout := cfg.ActionTimeoutMs
	if timeout <= 0 {
		timeout = 15000
	}

	if _, err := page.WaitForSelector(cfg.BookLinkSelector, playwright.PageWaitForSelectorOptions{
		Timeout: playwright.Float(timeout),
	}); err != nil {
		slog.Warn("collector: kitab selector gözlənmədi", "url", pageURL, "error", err)
	}

	locs, err := page.Locator(cfg.BookLinkSelector).All()
	if err != nil {
		slog.Error("collector: kitab linklər alınmadı", "url", pageURL, "error", err)
		return nil
	}

	seen := make(map[string]bool)
	var results []domain.BookURL
	for _, loc := range locs {
		href, err := loc.GetAttribute("href", playwright.LocatorGetAttributeOptions{
			Timeout: playwright.Float(3000),
		})
		if err != nil || strings.TrimSpace(href) == "" {
			continue
		}
		if strings.HasPrefix(href, "/") {
			href = cfg.Prefix + href
		}
		if seen[href] {
			continue
		}
		seen[href] = true
		results = append(results, domain.BookURL{SiteName: cfg.Name, URL: href})
	}
	return results
}

func runHook(page playwright.Page, h config.Hook, actionTimeout float64) {
	if actionTimeout <= 0 {
		actionTimeout = 15000
	}
	switch h.Type {
	case "wait_attached":
		sel := h.Selector
		if sel == "" {
			sel = "body"
		}
		if err := page.Locator(sel).First().WaitFor(playwright.LocatorWaitForOptions{
			State:   playwright.WaitForSelectorStateAttached,
			Timeout: playwright.Float(actionTimeout),
		}); err != nil {
			slog.Warn("hook: wait_attached uğursuz", "selector", sel, "error", err)
		}
	case "sleep":
		time.Sleep(time.Duration(h.Millis) * time.Millisecond)
	case "click_if_visible":
		loc := page.Locator(h.Selector).First()
		visible, _ := loc.IsVisible()
		if visible {
			_ = loc.Click(playwright.LocatorClickOptions{Timeout: playwright.Float(actionTimeout)})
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

func deduplicate(books []domain.BookURL) []domain.BookURL {
	seen := make(map[string]bool)
	var result []domain.BookURL
	for _, b := range books {
		if !seen[b.URL] {
			seen[b.URL] = true
			result = append(result, b)
		}
	}
	return result
}
