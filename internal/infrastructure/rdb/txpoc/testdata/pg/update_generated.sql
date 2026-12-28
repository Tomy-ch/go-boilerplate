-- 生成列へわざと書き、PostgreSQL が拒むことを確かめる。
UPDATE type_samples SET source_upper = $1 WHERE id = $2;
