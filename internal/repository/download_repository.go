package repository

import (
	"context"
	"fmt"

	"library_scraper/internal/domain"

	"github.com/jackc/pgx/v5/pgxpool"
)

type DownloadRepository struct {
	db *pgxpool.Pool
}

func NewDownloadRepository(db *pgxpool.Pool) *DownloadRepository {
	return &DownloadRepository{db: db}
}

// Insert — yüklənmiş faylı DB-yə yazır.
func (r *DownloadRepository) Insert(ctx context.Context, bookURLID int64, filePath, fileName string) (*domain.Download, error) {
	row := r.db.QueryRow(ctx, `
		INSERT INTO downloads (book_url_id, file_path, file_name)
		VALUES ($1, $2, $3)
		RETURNING id, book_url_id, file_path, file_name, downloaded_at
	`, bookURLID, filePath, fileName)

	var d domain.Download
	if err := row.Scan(&d.ID, &d.BookURLID, &d.FilePath, &d.FileName, &d.DownloadedAt); err != nil {
		return nil, fmt.Errorf("download insert: %w", err)
	}
	return &d, nil
}
