-- Saytların siyahısı
CREATE TABLE IF NOT EXISTS sites (
                                     id         BIGSERIAL PRIMARY KEY,
                                     name       TEXT NOT NULL UNIQUE,
                                     prefix     TEXT NOT NULL,
                                     created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Toplanmış kitab URL-ləri
CREATE TABLE IF NOT EXISTS book_urls (
                                         id           BIGSERIAL PRIMARY KEY,
                                         site_id      BIGINT NOT NULL REFERENCES sites(id),
                                         url          TEXT NOT NULL UNIQUE,
                                         status       TEXT NOT NULL DEFAULT 'pending', -- pending | downloaded | failed
                                         fail_reason  TEXT,
                                         created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
                                         updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_book_urls_status  ON book_urls(status);
CREATE INDEX IF NOT EXISTS idx_book_urls_site_id ON book_urls(site_id);

-- Yüklənmiş fayllar
CREATE TABLE IF NOT EXISTS downloads (
                                         id           BIGSERIAL PRIMARY KEY,
                                         book_url_id  BIGINT NOT NULL REFERENCES book_urls(id),
                                         file_path    TEXT NOT NULL,
                                         file_name    TEXT NOT NULL,
                                         downloaded_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);