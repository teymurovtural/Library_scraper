package repository

import (
	"context"
	"fmt"
	"strings"

	"library_scraper/internal/domain"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type BookURLRepository struct {
	db *pgxpool.Pool
}

func NewBookURLRepository(db *pgxpool.Pool) *BookURLRepository {
	return &BookURLRepository{db: db}
}

// BulkInsert — URL-ləri toplu şəkildə DB-yə yazır, hər URL üçün category çıxarır.
// Artıq mövcud olan URL-lər (UNIQUE conflict) atlanır.
func (r *BookURLRepository) BulkInsert(ctx context.Context, siteID int64, urls []string) (int, error) {
	if len(urls) == 0 {
		return 0, nil
	}

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("bulkInsert: tx başlamadı: %w", err)
	}
	defer tx.Rollback(ctx)

	inserted := 0
	for _, url := range urls {
		cat := extractCategory(url)
		tag, err := tx.Exec(ctx, `
			INSERT INTO book_urls (site_id, url, status, category)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (url) DO NOTHING
		`, siteID, url, domain.StatusPending, cat)
		if err != nil {
			return inserted, fmt.Errorf("bulkInsert: %w", err)
		}
		inserted += int(tag.RowsAffected())
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("bulkInsert: commit: %w", err)
	}
	return inserted, nil
}

// extractCategory — URL-dən kateqoriya adını çıxarır.
//
//	/kitab/roman/page/3/        → roman
//	/kitab/roman/123-kitab.html → roman
//	/kitab/123-kitab.html       → "" (kateqoriya yoxdur, birbaşa fayl)
func extractCategory(url string) string {
	const marker = "/kitab/"
	idx := strings.Index(url, marker)
	if idx == -1 {
		return ""
	}
	rest := url[idx+len(marker):]

	// Növbəti "/" qədər götür
	end := strings.Index(rest, "/")
	if end == -1 {
		// Slash yoxdur — birbaşa fayl adıdır, kateqoriya deyil
		return ""
	}

	segment := rest[:end]

	// .html ilə bitirsə — fayl adıdır, kateqoriya deyil
	if strings.HasSuffix(segment, ".html") {
		return ""
	}

	// "page" anomal URL üçün
	if segment == "page" {
		return ""
	}

	return segment
}

// GetCategories — DB-dəki bütün kateqoriyaları və statistikasını qaytarır.
func (r *BookURLRepository) GetCategories(ctx context.Context, siteName string) ([]domain.CategoryStat, error) {
	query := `
		SELECT b.category, COUNT(*) as total,
		       SUM(CASE WHEN b.status = 'pending'    THEN 1 ELSE 0 END) as pending,
		       SUM(CASE WHEN b.status = 'downloaded' THEN 1 ELSE 0 END) as downloaded,
		       SUM(CASE WHEN b.status = 'failed'     THEN 1 ELSE 0 END) as failed
		FROM book_urls b
		JOIN sites s ON s.id = b.site_id
		WHERE s.name = $1
		GROUP BY b.category
		ORDER BY b.category
	`
	rows, err := r.db.Query(ctx, query, siteName)
	if err != nil {
		return nil, fmt.Errorf("getCategories: %w", err)
	}
	defer rows.Close()

	var result []domain.CategoryStat
	for rows.Next() {
		var c domain.CategoryStat
		if err := rows.Scan(&c.Name, &c.Total, &c.Pending, &c.Downloaded, &c.Failed); err != nil {
			return nil, fmt.Errorf("getCategories scan: %w", err)
		}
		result = append(result, c)
	}
	return result, rows.Err()
}

// GetPendingByCategory — verilmiş kateqoriyanın pending URL-lərini qaytarır.
// category="" olsa bütün pending URL-lər qaytarılır.
func (r *BookURLRepository) GetPendingByCategory(ctx context.Context, siteName, category string, limit int) ([]domain.BookURL, error) {
	args := []any{siteName}
	query := `
		SELECT b.id, b.site_id, s.name, b.url, b.status, COALESCE(b.fail_reason,''), b.created_at, b.updated_at
		FROM book_urls b
		JOIN sites s ON s.id = b.site_id
		WHERE b.status = 'pending' AND s.name = $1
	`
	if category != "" {
		args = append(args, category)
		query += fmt.Sprintf(` AND b.category = $%d`, len(args))
	}
	if limit > 0 {
		args = append(args, limit)
		query += fmt.Sprintf(` LIMIT $%d`, len(args))
	}

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("getPendingByCategory: %w", err)
	}
	defer rows.Close()
	return scanBookURLs(rows)
}

// GetPending — köhnə metod, geriyə uyğunluq üçün saxlanılır.
func (r *BookURLRepository) GetPending(ctx context.Context, siteName string, limit int) ([]domain.BookURL, error) {
	return r.GetPendingByCategory(ctx, siteName, "", limit)
}

// MarkDownloaded — URL-i downloaded statusuna keçirir.
func (r *BookURLRepository) MarkDownloaded(ctx context.Context, id int64) error {
	_, err := r.db.Exec(ctx, `
		UPDATE book_urls SET status = 'downloaded', updated_at = NOW() WHERE id = $1
	`, id)
	return err
}

// MarkFailed — URL-i failed statusuna keçirir, səbəbi yazır.
func (r *BookURLRepository) MarkFailed(ctx context.Context, id int64, reason string) error {
	_, err := r.db.Exec(ctx, `
		UPDATE book_urls SET status = 'failed', fail_reason = $2, updated_at = NOW() WHERE id = $1
	`, id, reason)
	return err
}

// Stats — hər status üçün say qaytarır.
func (r *BookURLRepository) Stats(ctx context.Context, siteName string) (map[string]int, error) {
	query := `
		SELECT b.status, COUNT(*) FROM book_urls b
		JOIN sites s ON s.id = b.site_id
	`
	args := []any{}
	if siteName != "" {
		query += ` WHERE s.name = $1`
		args = append(args, siteName)
	}
	query += ` GROUP BY b.status`

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	stats := map[string]int{}
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			continue
		}
		stats[status] = count
	}
	return stats, nil
}

func scanBookURLs(rows pgx.Rows) ([]domain.BookURL, error) {
	var results []domain.BookURL
	for rows.Next() {
		var b domain.BookURL
		if err := rows.Scan(
			&b.ID, &b.SiteID, &b.SiteName, &b.URL,
			&b.Status, &b.FailReason, &b.CreatedAt, &b.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		results = append(results, b)
	}
	return results, rows.Err()
}
