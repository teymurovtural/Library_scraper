package domain

import "time"

// Site — sites cədvəlindəki bir sayt.
type Site struct {
	ID        int64
	Name      string
	Prefix    string
	CreatedAt time.Time
}

// BookURL — book_urls cədvəlindəki bir kitab URL-i.
type BookURL struct {
	ID         int64
	SiteID     int64
	SiteName   string // join üçün, DB-də saxlanmır
	URL        string
	Status     string // pending | downloaded | failed
	FailReason string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// Download — downloads cədvəlindəki bir yüklənmiş fayl.
type Download struct {
	ID           int64
	BookURLID    int64
	FilePath     string
	FileName     string
	DownloadedAt time.Time
}

// DownloadResult — bir kitabın yüklənmə nəticəsi.
type DownloadResult struct {
	BookURL  BookURL
	FilePath string
	Err      error
}

// CategoryStat — bir kateqoriyanın statistikası (download menyusu üçün).
type CategoryStat struct {
	Name       string
	Total      int
	Pending    int
	Downloaded int
	Failed     int
}

const (
	StatusPending    = "pending"
	StatusDownloaded = "downloaded"
	StatusFailed     = "failed"
)
