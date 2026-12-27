-- users の物理削除では、外部キーの検査が 1 行ごとに参照の有無をこの列で調べる。
-- 参照が無いことを確かめるために表の全体を読まないよう、索引を置く。
CREATE INDEX IF NOT EXISTS inquiry_messages_author_subject_id_idx ON inquiry_messages (author_subject_id);
