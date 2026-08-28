package repository

import (
	"context"
	"fmt"

	"library_scraper/internal/domain"

	"github.com/jackc/pgx/v5/pgxpool"
)

type SiteRepository struct {
	db *pgxpool.Pool
}

func NewSiteRepository(db *pgxpool.Pool) *SiteRepository {
	return &SiteRepository{db: db}
}

// Upsert — sayt yoxdursa yarat, varsa ID-ni qaytar.
func (r *SiteRepository) Upsert(ctx context.Context, name, prefix string) (*domain.Site, error) {
	row := r.db.QueryRow(ctx, `
		INSERT INTO sites (name, prefix)
		VALUES ($1, $2)
		ON CONFLICT (name) DO UPDATE SET prefix = EXCLUDED.prefix
		RETURNING id, name, prefix, created_at
	`, name, prefix)

	var s domain.Site
	if err := row.Scan(&s.ID, &s.Name, &s.Prefix, &s.CreatedAt); err != nil {
		return nil, fmt.Errorf("site upsert: %w", err)
	}
	return &s, nil
}

// GetByName — ada görə sayt tapır.
func (r *SiteRepository) GetByName(ctx context.Context, name string) (*domain.Site, error) {
	row := r.db.QueryRow(ctx, `
		SELECT id, name, prefix, created_at FROM sites WHERE name = $1
	`, name)

	var s domain.Site
	if err := row.Scan(&s.ID, &s.Name, &s.Prefix, &s.CreatedAt); err != nil {
		return nil, fmt.Errorf("site getByName: %w", err)
	}
	return &s, nil
}
