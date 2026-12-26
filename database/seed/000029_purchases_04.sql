INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('4c045951-0863-5d30-beca-877c1deb816e', 'cb96b69b-c003-5b48-aea2-8ae7607b897c', '18696a36-04a2-5d93-94d0-8e51d3abf45e', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 178400, 17840, 500, 196740, NOW() - INTERVAL '289 days', NOW() - INTERVAL '288 days', NULL, NOW() - INTERVAL '286 days', NOW() - INTERVAL '284 days', NOW() - INTERVAL '289 days', NOW() - INTERVAL '284 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('bc0aaa69-792b-596a-af65-e5653542c6dc', 'f32b9a50-fa2b-5640-b25b-3719c3416b70', '18696a36-04a2-5d93-94d0-8e51d3abf45e', '5c9a1f3b-2d4e-4b6f-9c8a-3e0d1f2b4c5d', 280135, 28013, 500, 308648, NOW() - INTERVAL '290 days', NOW() - INTERVAL '289 days', NULL, NOW() - INTERVAL '287 days', NULL, NOW() - INTERVAL '290 days', NOW() - INTERVAL '285 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('3468e43a-e8b7-591b-b73a-abf5354a66c0', '20b888d5-c384-51a7-85d3-ada37965e340', 'e554354a-4f9e-586b-9c2b-3596ca6a7b22', 'e328c9f7-ea8b-49a7-a798-77bc538e3ffe', 2414, 241, 500, 3155, NOW() - INTERVAL '169 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '169 days', NOW() - INTERVAL '164 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('b1af69a0-ff22-5545-9273-f7ccc05acd7d', '8785a2c6-e6f1-51c2-882d-f06b3c0d60a5', 'e554354a-4f9e-586b-9c2b-3596ca6a7b22', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 6884, 688, 500, 8072, NOW() - INTERVAL '170 days', NOW() - INTERVAL '169 days', NULL, NOW() - INTERVAL '167 days', NOW() - INTERVAL '165 days', NOW() - INTERVAL '170 days', NOW() - INTERVAL '165 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('3676e261-69f3-5e72-b906-370209b46c5f', 'eaf2274f-b0e8-5f52-a83f-7dbbe8cbd504', '6ea302d8-254b-56bc-b836-f78cd6059293', '4b8f0e2a-1c3d-4a5e-8b7f-2d9c0e1a3b4c', 375929, 37592, 500, 414021, NOW() - INTERVAL '19 days', NOW() - INTERVAL '18 days', NULL, NULL, NULL, NOW() - INTERVAL '19 days', NOW() - INTERVAL '14 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('580dbedb-3611-51f1-abf4-6a20a198b170', 'a7bddcd5-1098-59fc-b465-47e7eb0fc3bf', '6ea302d8-254b-56bc-b836-f78cd6059293', '1904bf76-7d37-4288-bc15-359d2512ac91', 85, 8, 500, 593, NOW() - INTERVAL '20 days', NOW() - INTERVAL '19 days', NULL, NOW() - INTERVAL '17 days', NOW() - INTERVAL '15 days', NOW() - INTERVAL '20 days', NOW() - INTERVAL '15 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('42d49c76-c720-51de-ab6a-117808a114ab', '73dd55eb-92a7-5e46-8ea4-916501917f9c', '6ea302d8-254b-56bc-b836-f78cd6059293', '323dee43-6553-4f9d-a55f-086ad5625eef', 26150, 2615, 500, 29265, NOW() - INTERVAL '21 days', NOW() - INTERVAL '20 days', NULL, NULL, NULL, NOW() - INTERVAL '21 days', NOW() - INTERVAL '16 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('7281c40a-c331-5004-be2a-a7cac23c545b', 'ffd8b4f9-2239-5fb6-a2b2-4dee0c08a61a', '6ea302d8-254b-56bc-b836-f78cd6059293', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 308589, 30858, 500, 339947, NOW() - INTERVAL '22 days', NOW() - INTERVAL '21 days', NULL, NOW() - INTERVAL '19 days', NOW() - INTERVAL '17 days', NOW() - INTERVAL '22 days', NOW() - INTERVAL '17 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('8a2c4795-ea76-5ee7-8b75-048c7d89e788', 'bb177391-43f3-55b8-bc1e-2a97cc56ef34', '6ea302d8-254b-56bc-b836-f78cd6059293', 'c6b37666-ffe3-4969-9de7-a7eb6ccd2d74', 120224, 12022, 500, 132746, NOW() - INTERVAL '23 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '23 days', NOW() - INTERVAL '18 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('28bc3948-c598-50ec-b601-0413b1f4bf37', '8b9dd601-adc7-56c2-a3fc-31d8305bd51d', '6ea302d8-254b-56bc-b836-f78cd6059293', '1904bf76-7d37-4288-bc15-359d2512ac91', 132, 13, 500, 645, NOW() - INTERVAL '24 days', NOW() - INTERVAL '23 days', NULL, NOW() - INTERVAL '21 days', NOW() - INTERVAL '19 days', NOW() - INTERVAL '24 days', NOW() - INTERVAL '19 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('d94839c1-9ac6-5b5a-a66d-d7c2149e4e96', '73398841-d979-5fcb-9210-33b3df3db7a6', 'cac76cb4-8939-5f5c-923b-505c2fea1d99', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 188533, 18853, 500, 207886, NOW() - INTERVAL '337 days', NOW() - INTERVAL '336 days', NULL, NOW() - INTERVAL '334 days', NOW() - INTERVAL '332 days', NOW() - INTERVAL '337 days', NOW() - INTERVAL '332 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('12bbcd53-888f-5201-b164-f6798113aeaa', '440adf82-f590-503b-9c6b-f71d4783ea9e', 'cac76cb4-8939-5f5c-923b-505c2fea1d99', 'c6b37666-ffe3-4969-9de7-a7eb6ccd2d74', 278635, 27863, 500, 306998, NOW() - INTERVAL '338 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '338 days', NOW() - INTERVAL '333 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('7f51353b-5a71-53dc-999d-ce04af72aeed', '02e94c7b-073d-5e1a-9edc-84e73aeb96d7', 'fdbfb954-15d1-558f-ad5f-5968760d5c86', '323dee43-6553-4f9d-a55f-086ad5625eef', 3306, 330, 500, 4136, NOW() - INTERVAL '152 days', NOW() - INTERVAL '151 days', NULL, NULL, NULL, NOW() - INTERVAL '152 days', NOW() - INTERVAL '147 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('ad15a9d4-c777-5010-b524-5093ee831c01', 'e2caa82f-1b38-5ed8-969a-04009a6a1a9a', 'fdbfb954-15d1-558f-ad5f-5968760d5c86', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 960, 96, 500, 1556, NOW() - INTERVAL '153 days', NOW() - INTERVAL '152 days', NULL, NOW() - INTERVAL '150 days', NOW() - INTERVAL '148 days', NOW() - INTERVAL '153 days', NOW() - INTERVAL '148 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('9f7078dd-576e-51b4-b65f-fe6afc9d2daa', 'b487704a-94c9-5917-bd27-9173bfee452e', '7aa6051f-cb7c-592d-baf6-1fd93ca20488', '5c9a1f3b-2d4e-4b6f-9c8a-3e0d1f2b4c5d', 148865, 14886, 500, 164251, NOW() - INTERVAL '510 days', NOW() - INTERVAL '509 days', NULL, NOW() - INTERVAL '507 days', NULL, NOW() - INTERVAL '510 days', NOW() - INTERVAL '505 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('4fef64b9-cfeb-505f-ad5e-acfdd9103070', '754d7292-5ca2-5e48-b845-027628dc1628', '7aa6051f-cb7c-592d-baf6-1fd93ca20488', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 626586, 62658, 500, 689744, NOW() - INTERVAL '511 days', NOW() - INTERVAL '510 days', NULL, NOW() - INTERVAL '508 days', NOW() - INTERVAL '506 days', NOW() - INTERVAL '511 days', NOW() - INTERVAL '506 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('6ef7a836-dac0-5456-a073-bddc5969ef47', 'a2bdf6a6-b9c8-5079-a6f0-b8f1412b5237', '7aa6051f-cb7c-592d-baf6-1fd93ca20488', '1904bf76-7d37-4288-bc15-359d2512ac91', 17320, 1732, 500, 19552, NOW() - INTERVAL '512 days', NOW() - INTERVAL '511 days', NULL, NOW() - INTERVAL '509 days', NOW() - INTERVAL '507 days', NOW() - INTERVAL '512 days', NOW() - INTERVAL '507 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('f7027eed-da02-5dc2-a8b2-9b394dbb70bb', 'f8c04b66-b791-5494-882c-d3ca4ca97b34', '7aa6051f-cb7c-592d-baf6-1fd93ca20488', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 39980, 3998, 500, 44478, NOW() - INTERVAL '513 days', NOW() - INTERVAL '512 days', NULL, NOW() - INTERVAL '510 days', NOW() - INTERVAL '508 days', NOW() - INTERVAL '513 days', NOW() - INTERVAL '508 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('34cbaf8b-09ae-5483-b6d1-ff97805ccffd', '2d7debc8-a98c-5915-a7ce-954cc9a619a1', '19411347-79f7-5477-bc01-165f8ce1fdbb', '1904bf76-7d37-4288-bc15-359d2512ac91', 16394, 1639, 500, 18533, NOW() - INTERVAL '123 days', NOW() - INTERVAL '122 days', NULL, NOW() - INTERVAL '120 days', NOW() - INTERVAL '118 days', NOW() - INTERVAL '123 days', NOW() - INTERVAL '118 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('64dea629-8c70-599b-a840-90919144d333', 'e412b416-f6dd-5dab-96bd-90a974509ea9', '19411347-79f7-5477-bc01-165f8ce1fdbb', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 3000, 300, 500, 3800, NOW() - INTERVAL '124 days', NOW() - INTERVAL '123 days', NULL, NOW() - INTERVAL '121 days', NOW() - INTERVAL '119 days', NOW() - INTERVAL '124 days', NOW() - INTERVAL '119 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('0e720512-4126-565c-a3fc-f680e7b2998b', '07b6ee67-efd9-5b88-8d46-f186629bc53a', '19411347-79f7-5477-bc01-165f8ce1fdbb', 'a66c996c-86b2-41d8-9bdd-9b685fb7c47d', 5439, 543, 500, 6482, NOW() - INTERVAL '1 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '1 days', NOW() - INTERVAL '0 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('2967365b-c2c1-5b9c-80eb-389e703578d5', '2f35de17-5e7f-528b-b1a3-8c1796403ee1', '19411347-79f7-5477-bc01-165f8ce1fdbb', '4b8f0e2a-1c3d-4a5e-8b7f-2d9c0e1a3b4c', 18600, 1860, 500, 20960, NOW() - INTERVAL '126 days', NOW() - INTERVAL '125 days', NULL, NULL, NULL, NOW() - INTERVAL '126 days', NOW() - INTERVAL '121 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('d09a8c05-b513-5e1e-beb8-5e76c2ef6ad8', '9d5d3e46-8146-5f80-9c7c-cd01477e82b8', '19411347-79f7-5477-bc01-165f8ce1fdbb', '1904bf76-7d37-4288-bc15-359d2512ac91', 59227, 5922, 500, 65649, NOW() - INTERVAL '127 days', NOW() - INTERVAL '126 days', NULL, NOW() - INTERVAL '124 days', NOW() - INTERVAL '122 days', NOW() - INTERVAL '127 days', NOW() - INTERVAL '122 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('c7f92df8-3664-56cd-80bf-93b24e80305f', '2650d4a3-fad6-56f3-9661-1ef6e4645054', '099bfa4f-4e6f-586d-af12-9bfce82cc552', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 9974, 997, 500, 11471, NOW() - INTERVAL '506 days', NOW() - INTERVAL '505 days', NULL, NOW() - INTERVAL '503 days', NOW() - INTERVAL '501 days', NOW() - INTERVAL '506 days', NOW() - INTERVAL '501 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('a1f4193c-1fa8-55f9-82af-3bbd828fb2cb', '42ed3cab-76bb-5697-ad9f-5030f66323db', '099bfa4f-4e6f-586d-af12-9bfce82cc552', '1904bf76-7d37-4288-bc15-359d2512ac91', 56527, 5652, 500, 62679, NOW() - INTERVAL '507 days', NOW() - INTERVAL '506 days', NULL, NOW() - INTERVAL '504 days', NOW() - INTERVAL '502 days', NOW() - INTERVAL '507 days', NOW() - INTERVAL '502 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('ee6f4555-4a73-5337-b62b-acc5d887afba', '515558d8-1686-533a-bf95-35888b4318e9', '315f985b-cccc-50a3-b084-6be7f9a49a03', '323dee43-6553-4f9d-a55f-086ad5625eef', 4314, 431, 500, 5245, NOW() - INTERVAL '1 days', NOW() - INTERVAL '0 days', NULL, NULL, NULL, NOW() - INTERVAL '1 days', NOW() - INTERVAL '0 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('a7d70270-e017-5acb-8f80-8a494bb59abb', 'b81e218c-b7b7-5fa7-bf79-e3859e055702', '315f985b-cccc-50a3-b084-6be7f9a49a03', 'a66c996c-86b2-41d8-9bdd-9b685fb7c47d', 37059, 3705, 500, 41264, NOW() - INTERVAL '6 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '6 days', NOW() - INTERVAL '1 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('dbafbb22-0f05-50bf-a59e-48a62f8b3c35', '2c518597-8c2a-54cb-8093-a05ad7c60638', '315f985b-cccc-50a3-b084-6be7f9a49a03', '1904bf76-7d37-4288-bc15-359d2512ac91', 7267, 726, 500, 8493, NOW() - INTERVAL '7 days', NOW() - INTERVAL '6 days', NULL, NOW() - INTERVAL '4 days', NOW() - INTERVAL '2 days', NOW() - INTERVAL '7 days', NOW() - INTERVAL '2 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('efe50688-c7c6-510f-9361-2db67d3d375c', '8857be9d-7ce5-5b94-bca1-7afcca0b6391', '315f985b-cccc-50a3-b084-6be7f9a49a03', 'e9d72547-adfe-48d9-9037-bd1f55d4158b', 1320, 132, 500, 1952, NOW() - INTERVAL '8 days', NULL, NOW() - INTERVAL '7 days', NULL, NULL, NOW() - INTERVAL '8 days', NOW() - INTERVAL '3 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('2d534529-fb62-5c0f-ae5d-cea04ff67b63', '5bbc6fa3-33e4-5853-a2f7-f9a5cdfa8cf1', '315f985b-cccc-50a3-b084-6be7f9a49a03', '5c9a1f3b-2d4e-4b6f-9c8a-3e0d1f2b4c5d', 3107, 310, 500, 3917, NOW() - INTERVAL '9 days', NOW() - INTERVAL '8 days', NULL, NOW() - INTERVAL '6 days', NULL, NOW() - INTERVAL '9 days', NOW() - INTERVAL '4 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('c5daba56-fce0-52b7-a3a9-69048ef4feb9', '537ab4d7-c7a2-5171-ba19-29b72d948d06', '8fda6537-8ae0-584c-aefa-211124150bf5', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 2100, 210, 500, 2810, NOW() - INTERVAL '473 days', NOW() - INTERVAL '472 days', NULL, NOW() - INTERVAL '470 days', NOW() - INTERVAL '468 days', NOW() - INTERVAL '473 days', NOW() - INTERVAL '468 days')
ON CONFLICT (id) DO NOTHING;
