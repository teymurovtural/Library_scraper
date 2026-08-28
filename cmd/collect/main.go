package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"library_scraper/internal/config"
	"library_scraper/internal/platform/database"
	"library_scraper/internal/platform/logger"
	"library_scraper/internal/repository"
	"library_scraper/internal/service/collector"

	"github.com/joho/godotenv"
	"github.com/playwright-community/playwright-go"
)

func main() {
	siteName := flag.String("site", "Kitab Yurdu", "Saytın adı")
	category := flag.String("category", "", "Yalnız bu kateqoriyanı yığ (boş = hamısı). Məs: biologiya")
	headless := flag.Bool("headless", true, "Headless browser")
	logLevel := flag.String("log", "info", "Log səviyyəsi")
	sitesFile := flag.String("sites", "sites.yaml", "sites.yaml yolu")
	cfgFile := flag.String("cfg", "downloader_configs.yaml", "downloader_configs.yaml yolu")
	flag.Parse()

	_ = godotenv.Load()
	if !isFlagPassed("headless") {
		*headless = isHeadless()
	}

	log := logger.New(*logLevel)
	slog.SetDefault(log)

	sites, err := config.LoadSites(*sitesFile)
	if err != nil {
		slog.Error("sites.yaml oxunmadı", "error", err)
		os.Exit(1)
	}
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

	siteRepo := repository.NewSiteRepository(db)
	bookURLRepo := repository.NewBookURLRepository(db)

	for _, site := range sites.Sites {
		if *siteName != "" && site.Name != *siteName {
			continue
		}
		siteCfg := config.FindSiteConfig(dlCfg.Sites, site.Prefix)
		if siteCfg == nil {
			slog.Warn("config tapılmadı", "site", site.Name)
			continue
		}

		dbSite, err := siteRepo.Upsert(ctx, site.Name, site.Prefix)
		if err != nil {
			slog.Error("site upsert uğursuz", "site", site.Name, "error", err)
			continue
		}

		if *category != "" {
			slog.Info("yığma başlayır", "site", site.Name, "category", *category)
		} else {
			slog.Info("yığma başlayır", "site", site.Name, "category", "[ hamısı ]")
		}

		pw, err := playwright.Run()
		if err != nil {
			slog.Error("playwright başlamadı", "error", err)
			os.Exit(1)
		}

		chromiumPath := getChromiumPath()
		slog.Info("konfiqurasiya", "headless", *headless)

		books := collector.Run(pw, *headless, chromiumPath, site, *siteCfg, *category)
		pw.Stop()

		// Deduplicate — eyni URL-ləri çıxart
		seen := make(map[string]bool)
		var uniqueURLs []string
		for _, b := range books {
			if !seen[b.URL] {
				seen[b.URL] = true
				uniqueURLs = append(uniqueURLs, b.URL)
			}
		}

		slog.Info("yığma bitdi", "site", site.Name, "unikal", len(uniqueURLs))

		if len(uniqueURLs) > 0 {
			inserted, err := bookURLRepo.BulkInsert(ctx, dbSite.ID, uniqueURLs)
			if err != nil {
				slog.Error("URL-lər DB-yə yazılmadı", "error", err)
			} else {
				slog.Info("DB-yə yazıldı", "yeni", inserted, "artiq_var", len(uniqueURLs)-inserted)
			}
		}

		// Kateqoriya üzrə statistika
		cats, _ := bookURLRepo.GetCategories(ctx, site.Name)
		for _, c := range cats {
			slog.Info("kateqoriya", "ad", c.Name, "pending", c.Pending, "downloaded", c.Downloaded, "failed", c.Failed)
		}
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

func init() {
	_ = fmt.Sprintf
}
