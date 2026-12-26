-- 一覧・検索・ページネーションの動作を確認できる程度の母数を持たせるための一般ユーザー。
-- 作成日時は既存 10 件の最古（2022-01-01）と最新（2025-04-01）の内側に収める。並び順を
-- created_at の降順で見るため、外側へ出ると先頭・末尾に来るユーザーが入れ替わる。
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('c23845a3-1bd6-5cc9-9aec-c6e824c65a17', 'Taro', 'Yamada', 'taro.yamada@example.com', '09011112233', '101caa1e-84e7-4ceb-9108-50d40b6be1a3', '渋谷区', '1-2-3', '渋谷第一ビル 5F', '150-0002', NULL, '2022-02-01T00:00:00', '2024-05-01T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('65ecbae0-cab1-57c0-9cd0-34699624342e', 'Hanako', 'Suzuki', 'hanako.suzuki@example.com', '09022223344', '08787d6f-9a19-46ad-aaa1-da3e369c343b', '横浜市西区', '2-4-6', 'みなとみらいレジデンス 802', '220-0012', NULL, '2022-03-15T00:00:00', '2025-01-20T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('3c6b7ebc-983e-518a-bbb9-4e287e18c84e', 'Kenji', 'Sato', 'kenji.sato@example.com', '08033334455', 'd647fc85-ff46-4530-88cb-198f4a68a9d7', '大阪市北区', '3-1-1', NULL, '530-0012', NULL, '2022-04-10T00:00:00', '2024-09-30T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('1d5b22a9-251d-5317-9bce-2039a364b9a8', 'Yui', 'Takahashi', 'yui.takahashi@example.com', '08044445566', '5418e9ff-1e62-44e0-a406-0a3bea37ce1d', '名古屋市中区', '4-5-6', '栄タワー 1201', '460-0008', NULL, '2022-05-05T00:00:00', '2025-02-14T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('12821ae8-ec9f-5105-8fee-047008a028bc', 'Shota', 'Tanaka', 'shota.tanaka@example.com', '07055556677', '058026a6-82d9-4538-9f45-e18a3cd8c99a', '福岡市博多区', '5-7-8', NULL, '812-0011', NULL, '2022-06-20T00:00:00', '2023-12-01T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('fd8ca491-4ab4-5d97-9dd9-d3ed72b19ed9', 'Aoi', 'Ito', 'aoi.ito@example.com', '07066667788', 'faba7bb2-f5a0-4a51-adae-1564929077b2', '札幌市中央区', '6-8-9', '大通コート 303', '060-0042', NULL, '2022-08-08T00:00:00', '2025-03-03T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('2825fd84-516e-51c8-b20f-89772f255a1d', 'Ren', 'Watanabe', 'ren.watanabe@example.com', '09077778899', '71e69706-5c1a-4cef-a7cb-c44b8b79c89b', '京都市下京区', '7-9-10', NULL, '600-8216', NULL, '2022-09-12T00:00:00', '2024-11-11T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('239351fa-4bec-556e-9e24-d9337464fe04', 'Sakura', 'Nakamura', 'sakura.nakamura@example.com', '09088889900', '0f8536a1-c1db-4d14-8d40-2e3f18b55b0d', '神戸市中央区', '8-10-11', '三宮スクエア 604', '650-0021', NULL, '2022-10-01T00:00:00', '2025-04-18T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('78444f50-4d29-5fd9-b601-62d1994bb589', 'Daiki', 'Kobayashi', 'daiki.kobayashi@example.com', '08099990011', 'd731fb02-faaa-4cb0-a926-d62ed57e3e80', '仙台市青葉区', '9-11-12', NULL, '980-0021', NULL, '2022-11-23T00:00:00', '2024-02-29T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('4b150976-de4c-59fa-8d79-f43cd2f2cec4', 'Mio', 'Yoshida', 'mio.yoshida@example.com', '08010101122', 'e3a32f7e-9625-4f8a-b5cd-00683c03b4e0', '広島市中区', '10-12-13', '紙屋町ビル 7F', '730-0031', NULL, '2022-12-05T00:00:00', '2025-05-09T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('afce6709-93bd-52ff-af81-0b39c9ea27ed', 'Haruto', 'Yamamoto', 'haruto.yamamoto@example.com', '07011113344', '3804d878-7624-45be-b3e9-b75a17f8ba78', '静岡市葵区', '11-13-14', NULL, '420-0851', NULL, '2023-01-17T00:00:00', '2024-06-21T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('76f87f1f-657a-5aa6-99e2-16a66edd3725', 'Rin', 'Sasaki', 'rin.sasaki@example.com', '07022224455', '0e182d9a-1626-488f-9706-a2b3a0da6433', '新潟市中央区', '12-14-15', '万代シティ 205', '950-0088', NULL, '2023-02-02T00:00:00', '2025-01-08T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('826bbb60-5f49-5560-a6a9-45b61f7351c7', 'Sota', 'Yamaguchi', 'sota.yamaguchi@example.com', '09033335566', '2bae289c-3083-429d-8bb3-d5d5b2af5510', '岡山市北区', '13-15-16', NULL, '700-0901', NULL, '2023-03-14T00:00:00', '2024-08-16T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('18696a36-04a2-5d93-94d0-8e51d3abf45e', 'Hina', 'Matsumoto', 'hina.matsumoto@example.com', '09044446677', '70930f26-e400-4a64-a328-963f2f16b062', '熊本市中央区', '14-16-17', '下通アネックス 401', '860-0807', NULL, '2023-04-26T00:00:00', '2025-02-27T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('e554354a-4f9e-586b-9c2b-3596ca6a7b22', 'Yuto', 'Inoue', 'yuto.inoue@example.com', '08055557788', '2bb2ec61-2276-4ffd-b231-1fea95041d3b', '長野市', '15-17-18', NULL, '380-0824', NULL, '2023-05-30T00:00:00', '2024-10-04T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('6ea302d8-254b-56bc-b836-f78cd6059293', 'Nanami', 'Kimura', 'nanami.kimura@example.com', '08066668899', '5dace767-df5f-4751-82fd-0324862a0900', '金沢市', '16-18-19', '香林坊プレイス 902', '920-0961', NULL, '2023-06-11T00:00:00', '2025-03-22T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('cac76cb4-8939-5f5c-923b-505c2fea1d99', 'Kaito', 'Hayashi', 'kaito.hayashi@example.com', '07077779900', '0775fe11-df27-4488-92de-018b4fae66b1', '岐阜市', '17-19-20', NULL, '500-8833', NULL, '2023-07-19T00:00:00', '2024-12-13T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('fdbfb954-15d1-558f-ad5f-5968760d5c86', 'Koharu', 'Shimizu', 'koharu.shimizu@example.com', '07088880011', '24e59f84-7dab-4581-9a6e-53638dd9a1b3', '津市', '18-20-21', '津セントラル 106', '514-0009', NULL, '2023-08-24T00:00:00', '2025-04-02T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('7aa6051f-cb7c-592d-baf6-1fd93ca20488', 'Riku', 'Yamazaki', 'riku.yamazaki@example.com', '09099991122', 'e38b17a2-76b9-4f13-987b-b89376adcf0b', '前橋市', '19-21-22', NULL, '371-0022', NULL, '2023-09-07T00:00:00', '2024-03-18T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('19411347-79f7-5477-bc01-165f8ce1fdbb', 'Akari', 'Mori', 'akari.mori@example.com', '09012122323', 'b91dad53-547a-444f-a02c-8919ef91f759', '宇都宮市', '20-22-23', '宇都宮パークサイド 508', '320-0802', NULL, '2023-10-15T00:00:00', '2025-05-25T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('099bfa4f-4e6f-586d-af12-9bfce82cc552', 'Sora', 'Abe', 'sora.abe@example.com', '08023233434', 'e1b5b55f-181b-47d0-afd0-92f2bb6e437b', '水戸市', '21-23-24', NULL, '310-0021', NULL, '2023-11-28T00:00:00', '2024-07-07T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('315f985b-cccc-50a3-b084-6be7f9a49a03', 'Yuna', 'Ikeda', 'yuna.ikeda@example.com', '08034344545', '81fd5704-50a9-4c1b-8f92-799ff33c2b70', '千葉市中央区', '22-24-25', '千葉中央ハイツ 703', '260-0013', NULL, '2023-12-09T00:00:00', '2025-01-31T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('8fda6537-8ae0-584c-aefa-211124150bf5', 'Asahi', 'Hashimoto', 'asahi.hashimoto@example.com', '07045455656', '30810788-bc8b-4828-a8b8-0a249abd3a41', 'さいたま市大宮区', '23-25-26', NULL, '330-0846', NULL, '2024-01-20T00:00:00', '2024-09-14T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('442f24ed-a54e-5ec8-882c-ebee3fbdb071', 'Ichika', 'Ishikawa', 'ichika.ishikawa@example.com', '07056566767', 'ae92457f-5dd7-4e0a-b3c8-220ed572014a', '甲府市', '24-26-27', '甲府駅前ビル 2F', '400-0031', NULL, '2024-02-06T00:00:00', '2025-02-06T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('589dd2fc-09e0-55d2-83d9-93bc93719f49', 'Minato', 'Yamashita', 'minato.yamashita@example.com', '09067677878', '325640f7-3297-459a-9233-d3661a259cd6', '郡山市', '25-27-28', NULL, '963-8004', NULL, '2024-03-11T00:00:00', '2024-11-25T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('bb4a53ae-7064-515f-b795-16c9544c8bae', 'Tsumugi', 'Ogawa', 'tsumugi.ogawa@example.com', '09078788989', '212f525e-ffab-4523-9ec0-8af76e006fe3', '盛岡市', '26-28-29', '盛岡中央アパート 301', '020-0021', NULL, '2024-04-22T00:00:00', '2025-03-15T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('6d24fed9-a0f6-57b2-9213-d18e25697f11', 'Itsuki', 'Ishii', 'itsuki.ishii@example.com', '08089899090', '705349ae-d6d8-48ad-8263-6ab48cc9201b', '青森市', '27-29-30', NULL, '030-0801', NULL, '2024-05-13T00:00:00', '2024-12-28T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('94e379c1-2899-5023-9edd-7acbce6cacb1', 'Ema', 'Hasegawa', 'ema.hasegawa@example.com', '08090900101', '6a1bade8-f045-40d0-8add-79c423bd4b6d', '秋田市', '28-30-31', '秋田駅東ハイム 404', '010-0001', NULL, '2024-06-04T00:00:00', '2025-04-29T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('8502e70f-40a5-5868-ab51-c9d97bcb95c4', 'Yamato', 'Kondo', 'yamato.kondo@example.com', '07001011212', '789acf37-4099-48d9-9131-da685d5aa65c', '山形市', '29-31-32', NULL, '990-0031', NULL, '2024-07-16T00:00:00', '2025-01-12T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('caa57b5c-91bb-52e9-972c-911dcdacc295', 'Mei', 'Saito', 'mei.saito@example.com', '07013132424', 'b059e017-031d-4a3b-a316-3aba80ce4954', '富山市', '30-32-33', '富山シティタワー 1105', '930-0002', NULL, '2024-08-27T00:00:00', '2025-05-30T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('71f89245-d449-5ddb-a98f-3a806bce4a9a', 'Souta', 'Sakamoto', 'souta.sakamoto@example.com', '09024243535', 'ac7ecc45-1af8-4f9d-b36f-aef4cb199a4c', '福井市', '31-33-34', NULL, '910-0005', NULL, '2024-09-08T00:00:00', '2025-02-19T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('5c9b4068-c5e9-557d-bd64-7b8db01082af', 'Himari', 'Endo', 'himari.endo@example.com', '09035354646', '7d22118d-39df-41d5-beee-53af6b4feacf', '大津市', '32-34-35', '大津レイクビュー 802', '520-0043', NULL, '2024-10-19T00:00:00', '2025-04-07T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('7995788f-c550-5493-b580-90005e775170', 'Aoto', 'Aoki', 'aoto.aoki@example.com', '08046465757', 'e60e8b94-8505-4fef-ab41-8712860a08f7', '奈良市', '33-35-36', NULL, '630-8122', NULL, '2024-11-30T00:00:00', '2025-03-27T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('3bff4778-3d35-5d80-bb55-9f18235eb966', 'Tsubasa', 'Fujita', 'tsubasa.fujita@example.com', '08057576868', '52a4b2ce-7045-4ff3-a223-65fe9123fd3a', '和歌山市', '34-36-37', '和歌山駅前ビル 6F', '640-8331', NULL, '2024-12-21T00:00:00', '2025-05-16T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('9fa5e3e3-2c60-5402-b938-2eb1f731227a', 'Kanade', 'Okada', 'kanade.okada@example.com', '07068687979', 'a2027e6f-ae69-4438-b4bd-ee76b1d68073', '高松市', '35-37-38', NULL, '760-0018', NULL, '2025-01-09T00:00:00', '2025-04-24T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('ed9927ae-262e-5371-acad-dd513208afe2', 'Nagisa', 'Goto', 'nagisa.goto@example.com', '07079798080', '7c33e32c-83cc-4719-a22c-5a867ade29e1', '松山市', '36-38-39', '松山中央マンション 507', '790-0001', NULL, '2025-02-14T00:00:00', '2025-05-05T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('b974d326-705d-5662-9feb-f32d83f7dc4c', 'Rui', 'Fujii', 'rui.fujii@example.com', '09080809191', 'a03aaec4-3bd6-4bfb-8e47-2fbfa026d344', '鹿児島市', '37-39-40', NULL, '892-0842', NULL, '2025-03-25T00:00:00', '2025-05-28T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('857ef3b9-8241-57b7-ad25-7fb015dc41a8', 'Naoki', 'Nishimura', 'naoki.nishimura@example.com', '09091910202', '55325af0-f741-44dd-b918-a51452a202fe', '那覇市', '38-40-41', '那覇ベイサイド 209', '900-0013', '2024-09-01T00:00:00', '2023-12-15T00:00:00', '2024-08-01T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('8bb1ee74-4950-565c-892f-20f5b7f5c2c1', 'Riko', 'Fukuda', 'riko.fukuda@example.com', '08002021313', '73ec142b-8b46-4d8c-880f-04c1df1ae009', '長崎市', '39-41-42', NULL, '850-0031', '2024-11-05T00:00:00', '2024-02-20T00:00:00', '2024-10-10T00:00:00')
ON CONFLICT (id) DO NOTHING;
INSERT INTO users (id, first_name, last_name, email, phone, prefecture_id, city, street, building, postal_code, deleted_at, created_at, updated_at) VALUES
    ('958fe254-92fc-5177-aed0-b584e79d1c8c', 'Kazuma', 'Ota', 'kazuma.ota@example.com', '08014142525', '89ce0b0b-4cba-4681-816f-d2320ca79879', '大分市', '40-42-43', '大分駅南ハイツ 604', '870-0026', '2025-02-10T00:00:00', '2024-05-08T00:00:00', '2025-01-15T00:00:00')
ON CONFLICT (id) DO NOTHING;
