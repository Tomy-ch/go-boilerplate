-- 生成物から列が消えたとき、その列を使う呼び出しがビルドで止まることを確かめるための変更です。

ALTER TABLE products DROP COLUMN description;
