-- book_urls cədvəlinə category sütunu əlavə et
-- URL-dən avtomatik çıxarılır: /kitab/roman/ → roman
ALTER TABLE book_urls ADD COLUMN IF NOT EXISTS category TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_book_urls_category ON book_urls(category);