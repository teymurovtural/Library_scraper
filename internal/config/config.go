package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

type SiteEntry struct {
	Name   string `yaml:"name"`
	URL    string `yaml:"url"`
	Prefix string `yaml:"prefix"`
}

type SitesConfig struct {
	Sites []SiteEntry `yaml:"sites"`
}

type Hook struct {
	Type     string `yaml:"type"`
	Selector string `yaml:"selector,omitempty"`
	Millis   int    `yaml:"millis,omitempty"`
	CSS      string `yaml:"css,omitempty"`
	JS       string `yaml:"js,omitempty"`
}

type PaginationConfig struct {
	PageLinkSelector string `yaml:"page_link_selector,omitempty"`
	MaxPages         int    `yaml:"max_pages"`
}

// ScrollConfig — download düyməsini scroll edərək tapmaq üçün.
type ScrollConfig struct {
	Enabled     bool `yaml:"enabled"`
	Steps       int  `yaml:"steps"`
	StepDelayMs int  `yaml:"step_delay_ms"`
}

type DownloaderSiteConfig struct {
	Prefix string `yaml:"prefix"`
	Name   string `yaml:"name"`

	CategoryLinkSelector string `yaml:"category_link_selector,omitempty"`
	BookLinkSelector     string `yaml:"book_link_selector"`

	Pagination PaginationConfig `yaml:"pagination"`

	ActionTimeoutMs  float64      `yaml:"action_timeout_ms,omitempty"`
	PreHooks         []Hook       `yaml:"pre_hooks,omitempty"`
	DownloadSelector string       `yaml:"download_selector"`
	Scroll           ScrollConfig `yaml:"scroll"`
	InitURL          string       `yaml:"init_url,omitempty"`
}

type DownloaderConfig struct {
	Sites []DownloaderSiteConfig `yaml:"sites"`
}

func LoadSites(path string) (*SitesConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: sites faylı oxunmadı [%s]: %w", path, err)
	}
	var cfg SitesConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("config: sites yaml parse edilmədi: %w", err)
	}
	return &cfg, nil
}

func LoadDownloaderConfigs(path string) (*DownloaderConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: downloader_configs faylı oxunmadı [%s]: %w", path, err)
	}
	var cfg DownloaderConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("config: downloader_configs yaml parse edilmədi: %w", err)
	}
	return &cfg, nil
}

func FindSiteConfig(configs []DownloaderSiteConfig, prefix string) *DownloaderSiteConfig {
	for i := range configs {
		if configs[i].Prefix == prefix {
			return &configs[i]
		}
	}
	return nil
}
