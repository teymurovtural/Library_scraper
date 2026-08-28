package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"library_scraper/internal/config"
	"library_scraper/internal/domain"
	"library_scraper/internal/platform/database"
	"library_scraper/internal/platform/logger"
	"library_scraper/internal/repository"
	"library_scraper/internal/service/downloader"

	"github.com/joho/godotenv"
	"github.com/playwright-community/playwright-go"
)

func main() {
	siteName := flag.String("site", "Kitab Yurdu", "Saytın adı")
	category := flag.String("category", "", "Birbaşa kateqoriya (menyusuz). Məs: biologiya")
	headless := flag.Bool("headless", true, "Headless browser")
	logLevel := flag.String("log", "info", "Log səviyyəsi")
	cfgFile := flag.String("cfg", "downloader_configs.yaml", "downloader_configs.yaml yolu")
	downloadsDir := flag.String("downloads", "downloads", "Faylların saxlanılacağı qovluq")
	flag.Parse()

	_ = godotenv.Load()
	if !isFlagPassed("headless") {
		*headless = isHeadless()
	}

	log := logger.New(*logLevel)
	slog.SetDefault(log)

	dlCfg, err := config.LoadDownloaderConfigs(*cfgFile)
	if err != nil {
		slog.Error("downloader_configs.yaml oxunmadı", "error", err)
		os.Exit(1)
	}

	ctx := context.Background()
	db, err := database.Connect(ctx)
	if err != nil {
		slog.Error("DB bağlantısı uğursuz", "error", err)
		os.Exit(1)
	}
	defer db.Close()
	slog.Info("DB bağlandı")

	bookURLRepo := repository.NewBookURLRepository(db)
	downloadRepo := repository.NewDownloadRepository(db)

	// Kateqoriyanı flag-dən al və ya interaktiv menyudan seç
	selectedCategory := *category
	if selectedCategory == "" {
		categories, err := bookURLRepo.GetCategories(ctx, *siteName)
		if err != nil {
			slog.Error("kateqoriyalar alınmadı", "error", err)
			os.Exit(1)
		}
		if len(categories) == 0 {
			fmt.Println("DB-də heç bir URL tapılmadı. Əvvəlcə 'task collect' işlədin.")
			os.Exit(0)
		}
		selectedCategory = showCategoryMenu(categories)
	}

	// Download qovluğu
	var downloadDir string
	if selectedCategory == "" {
		downloadDir = filepath.Join(*downloadsDir, sanitizeName(*siteName))
	} else {
		downloadDir = filepath.Join(*downloadsDir, sanitizeName(*siteName), sanitizeName(selectedCategory))
	}
	fmt.Printf("\nYükləmə qovluğu: %s\n\n", downloadDir)

	// Pending kitabları al
	books, err := bookURLRepo.GetPendingByCategory(ctx, *siteName, selectedCategory, 0)
	if err != nil {
		slog.Error("pending URL-lər alınmadı", "error", err)
		os.Exit(1)
	}

	if len(books) == 0 {
		fmt.Println("Yüklənəcək kitab yoxdur (hamısı artıq yüklənib və ya tapılmadı).")
		os.Exit(0)
	}

	fmt.Printf("Yüklənəcək kitab sayı: %d\n\n", len(books))

	// Playwright
	pw, err := playwright.Run()
	if err != nil {
		slog.Error("playwright başlamadı", "error", err)
		os.Exit(1)
	}
	defer pw.Stop()

	chromiumPath := getChromiumPath()

	siteCfg := findConfigByName(dlCfg.Sites, *siteName)
	if siteCfg == nil {
		slog.Error("site config tapılmadı", "site", *siteName)
		os.Exit(1)
	}

	slog.Info("yükləmə başladı", "site", *siteName, "category", selectedCategory, "count", len(books), "dir", downloadDir)

	results := downloader.Run(pw, *headless, chromiumPath, books, *siteCfg, downloadDir)

	ok, fail := 0, 0
	for _, r := range results {
		if r.Err != nil {
			fail++
			bookURLRepo.MarkFailed(ctx, r.BookURL.ID, r.Err.Error())
		} else {
			ok++
			bookURLRepo.MarkDownloaded(ctx, r.BookURL.ID)
			fileName := filepath.Base(r.FilePath)
			downloadRepo.Insert(ctx, r.BookURL.ID, r.FilePath, fileName)
		}
	}

	slog.Info("yükləmə bitdi", "ok", ok, "fail", fail)
	stats, _ := bookURLRepo.Stats(ctx, *siteName)
	slog.Info("ümumi statistika", "stats", stats)
}

func showCategoryMenu(categories []domain.CategoryStat) string {
	fmt.Println("┌─────────────────────────────────────────────────────┐")
	fmt.Println("│           Hansı kateqoriyanı yükləmək istəyirsən?  │")
	fmt.Println("├─────────────────────────────────────────────────────┤")

	totalPending := 0
	for _, c := range categories {
		totalPending += c.Pending
	}

	fmt.Printf("│  %2d) %-30s  pending: %-6d │\n", 0, "[ Hamısı ]", totalPending)
	fmt.Println("├─────────────────────────────────────────────────────┤")

	for i, c := range categories {
		marker := ""
		if c.Pending == 0 {
			marker = " ✓"
		}
		displayName := c.Name
		if displayName == "" {
			displayName = "[ kateqoriyasız ]"
		}
		fmt.Printf("│  %2d) %-30s  pending: %-6d│\n", i+1, displayName+marker, c.Pending)
	}

	fmt.Println("└─────────────────────────────────────────────────────┘")

	reader := bufio.NewReader(os.Stdin)
	for {
		fmt.Print("Seçim (nömrə yaz): ")
		line, _ := reader.ReadString('\n')
		line = strings.TrimSpace(line)
		n, err := strconv.Atoi(line)
		if err != nil || n < 0 || n > len(categories) {
			fmt.Printf("Xəta: 0 ilə %d arasında nömrə yaz.\n", len(categories))
			continue
		}
		if n == 0 {
			return ""
		}
		return categories[n-1].Name
		// boş category "" qaytarılsa da GetPendingByCategory hamısını qaytarır
	}
}

func isFlagPassed(name string) bool {
	found := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}

func isHeadless() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("HEADLESS")))
	if v == "false" || v == "0" {
		return false
	}
	return true
}

func findConfigByName(configs []config.DownloaderSiteConfig, name string) *config.DownloaderSiteConfig {
	for i := range configs {
		if configs[i].Name == name {
			return &configs[i]
		}
	}
	return nil
}

func getChromiumPath() *string {
	base := os.Getenv("USERPROFILE") + `\AppData\Local\ms-playwright`
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	exeNames := []string{
		`chrome-win64\chrome.exe`,
		`chrome-win\chrome.exe`,
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if len(name) < 8 || name[:8] != "chromium" {
			continue
		}
		for _, exe := range exeNames {
			p := base + `\` + name + `\` + exe
			if _, err := os.Stat(p); err == nil {
				slog.Info("chromium tapıldı", "path", p)
				return &p
			}
		}
	}
	return nil
}

func sanitizeName(name string) string {
	result := ""
	for _, r := range name {
		switch {
		case r == ' ':
			result += "_"
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '_' || r == '-':
			result += string(r)
		}
	}
	return result
}
