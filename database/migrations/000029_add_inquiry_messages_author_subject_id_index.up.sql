-- users の物理削除では、外部キーの検査が 1 行ごとにこの列を引く。索引が無いと、そのたびに表の全体を読む。
CREATE INDEX IF NOT EXISTS inquiry_messages_author_subject_id_idx ON inquiry_messages (author_subject_id);
