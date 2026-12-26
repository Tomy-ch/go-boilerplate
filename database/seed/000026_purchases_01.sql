-- 購入履歴。論理削除されていないユーザーにだけ持たせる（購入を持つユーザーは userpurge が
-- 物理削除しない。internal/controller/job/userpurge/README.md）。
-- 金額は USD セントの整数で、ドメインの計算式（docs/spec/domain/purchase.md）に一致させる。
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('b6636865-c8e4-5c65-ba03-f372e0f020c9', 'fbc59a03-c426-51d8-bb2d-de4f9eb7b016', '550e8400-e29b-41d4-a716-446655440000', '1904bf76-7d37-4288-bc15-359d2512ac91', 11000, 1100, 500, 12600, NOW() - INTERVAL '428 days', NOW() - INTERVAL '427 days', NULL, NOW() - INTERVAL '425 days', NOW() - INTERVAL '423 days', NOW() - INTERVAL '428 days', NOW() - INTERVAL '423 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('c11c0429-c505-56c8-aac3-ef1b04ea8ae8', '17e348c7-e685-5653-a2b3-fe6a913ae16e', '550e8400-e29b-41d4-a716-446655440000', '323dee43-6553-4f9d-a55f-086ad5625eef', 30801, 3080, 500, 34381, NOW() - INTERVAL '429 days', NOW() - INTERVAL '428 days', NULL, NULL, NULL, NOW() - INTERVAL '429 days', NOW() - INTERVAL '424 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('497317b8-973b-57bb-80ec-da87d153b771', 'bb0e5118-3df1-55c5-b2c3-5a85116a38c7', '550e8400-e29b-41d4-a716-446655440000', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 22853, 2285, 500, 25638, NOW() - INTERVAL '430 days', NOW() - INTERVAL '429 days', NULL, NOW() - INTERVAL '427 days', NOW() - INTERVAL '425 days', NOW() - INTERVAL '430 days', NOW() - INTERVAL '425 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('889b70d1-8548-5c18-b17f-02f6b1e80b88', '86cec43f-8738-516f-bd90-81bc4686f6ae', '550e8400-e29b-41d4-a716-446655440000', 'c6b37666-ffe3-4969-9de7-a7eb6ccd2d74', 132001, 13200, 500, 145701, NOW() - INTERVAL '431 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '431 days', NOW() - INTERVAL '426 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('e00e052d-28e8-5f03-ba89-1c9653972849', '54d4e793-c94f-526e-b1f9-bf854045c1bd', 'a95a2dd3-2b37-4def-8041-23d2138faccc', '1904bf76-7d37-4288-bc15-359d2512ac91', 2120, 212, 500, 2832, NOW() - INTERVAL '512 days', NOW() - INTERVAL '511 days', NULL, NOW() - INTERVAL '509 days', NOW() - INTERVAL '507 days', NOW() - INTERVAL '512 days', NOW() - INTERVAL '507 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('211f6253-673b-52f9-a803-9bdf971299a8', '349e815b-0a10-5533-8284-ff16ab65a55f', 'a95a2dd3-2b37-4def-8041-23d2138faccc', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 1895, 189, 500, 2584, NOW() - INTERVAL '513 days', NOW() - INTERVAL '512 days', NULL, NOW() - INTERVAL '510 days', NOW() - INTERVAL '508 days', NOW() - INTERVAL '513 days', NOW() - INTERVAL '508 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('99c5a687-9c6b-524c-bad3-644f06aa546d', '66efb96f-c7cb-557a-b407-20b170efd6f2', 'a95a2dd3-2b37-4def-8041-23d2138faccc', '5c9a1f3b-2d4e-4b6f-9c8a-3e0d1f2b4c5d', 6776, 677, 500, 7953, NOW() - INTERVAL '514 days', NOW() - INTERVAL '513 days', NULL, NOW() - INTERVAL '511 days', NULL, NOW() - INTERVAL '514 days', NOW() - INTERVAL '509 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('ed31d490-cc0b-59b1-a18f-107e60a46bbf', '1aa1ffe6-eb8f-5375-ad6b-ea75d1fe1f93', 'a95a2dd3-2b37-4def-8041-23d2138faccc', '4b8f0e2a-1c3d-4a5e-8b7f-2d9c0e1a3b4c', 2052, 205, 500, 2757, NOW() - INTERVAL '3 days', NOW() - INTERVAL '2 days', NULL, NULL, NULL, NOW() - INTERVAL '3 days', NOW() - INTERVAL '0 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('399cd553-4be5-555b-8d4b-03e71115e8f5', 'fe3efe13-c455-554c-b57d-8c264d09b75c', 'a95a2dd3-2b37-4def-8041-23d2138faccc', '1904bf76-7d37-4288-bc15-359d2512ac91', 530, 53, 500, 1083, NOW() - INTERVAL '516 days', NOW() - INTERVAL '515 days', NULL, NOW() - INTERVAL '513 days', NOW() - INTERVAL '511 days', NOW() - INTERVAL '516 days', NOW() - INTERVAL '511 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('fb2670e2-434e-5b44-b5ec-913cf1c00b39', '38d23691-78b1-58ed-bd4f-5252afe53f96', '0b393ac1-b8a2-4f69-8972-de680aeb0a95', 'a66c996c-86b2-41d8-9bdd-9b685fb7c47d', 322250, 32225, 500, 354975, NOW() - INTERVAL '3 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '3 days', NOW() - INTERVAL '0 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('be59f341-2d5b-5973-9672-1eb359ad3583', 'a757f403-eb72-58c3-b5f3-370d1d2260ba', '0b393ac1-b8a2-4f69-8972-de680aeb0a95', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 219, 21, 500, 740, NOW() - INTERVAL '196 days', NOW() - INTERVAL '195 days', NULL, NOW() - INTERVAL '193 days', NOW() - INTERVAL '191 days', NOW() - INTERVAL '196 days', NOW() - INTERVAL '191 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('8b91040a-ac38-5ac0-a495-ed42e69db228', '49bb3f70-1f97-5f2a-a90a-45f975813306', '0b393ac1-b8a2-4f69-8972-de680aeb0a95', '5c9a1f3b-2d4e-4b6f-9c8a-3e0d1f2b4c5d', 30798, 3079, 500, 34377, NOW() - INTERVAL '197 days', NOW() - INTERVAL '196 days', NULL, NOW() - INTERVAL '194 days', NULL, NOW() - INTERVAL '197 days', NOW() - INTERVAL '192 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('0842e14a-1845-55cc-ad4e-207152e599c1', 'c8fa4167-8740-5061-bb7b-154b216c8650', '0b393ac1-b8a2-4f69-8972-de680aeb0a95', '4b8f0e2a-1c3d-4a5e-8b7f-2d9c0e1a3b4c', 242293, 24229, 500, 267022, NOW() - INTERVAL '198 days', NOW() - INTERVAL '197 days', NULL, NULL, NULL, NOW() - INTERVAL '198 days', NOW() - INTERVAL '193 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('de0c2e36-2f58-5db8-8d94-ad22cf098dda', '862b66dc-3735-554b-81d0-e7ed5f730ca4', '090f5b51-37ac-4413-b326-1709ae4661f4', '1904bf76-7d37-4288-bc15-359d2512ac91', 1320, 132, 500, 1952, NOW() - INTERVAL '36 days', NOW() - INTERVAL '35 days', NULL, NOW() - INTERVAL '33 days', NOW() - INTERVAL '31 days', NOW() - INTERVAL '36 days', NOW() - INTERVAL '31 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('d28b67d4-4510-5b95-90ac-6edb27c6ab13', '899e36e2-d93e-5503-9602-05a19cf521bc', '090f5b51-37ac-4413-b326-1709ae4661f4', '323dee43-6553-4f9d-a55f-086ad5625eef', 6471, 647, 500, 7618, NOW() - INTERVAL '37 days', NOW() - INTERVAL '36 days', NULL, NULL, NULL, NOW() - INTERVAL '37 days', NOW() - INTERVAL '32 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('fc1d31a1-5dfe-508f-8c8a-5f8fa220fec0', 'c3c9359a-1ce6-58b1-b796-9afb991f95d6', '090f5b51-37ac-4413-b326-1709ae4661f4', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 10812, 1081, 500, 12393, NOW() - INTERVAL '38 days', NOW() - INTERVAL '37 days', NULL, NOW() - INTERVAL '35 days', NOW() - INTERVAL '33 days', NOW() - INTERVAL '38 days', NOW() - INTERVAL '33 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('f5ae77cb-d5f3-52fe-b8ef-49cb744b58bb', '299bfcfd-6efc-5787-8ffa-bae05ab7eca7', '090f5b51-37ac-4413-b326-1709ae4661f4', 'c6b37666-ffe3-4969-9de7-a7eb6ccd2d74', 4753, 475, 500, 5728, NOW() - INTERVAL '39 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '39 days', NOW() - INTERVAL '34 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('a8704692-2a97-5cc3-8c65-e8a5f8d597ba', '7099abb1-2295-5f6a-a6ec-4e9ec30c93f0', '090f5b51-37ac-4413-b326-1709ae4661f4', '1904bf76-7d37-4288-bc15-359d2512ac91', 2200, 220, 500, 2920, NOW() - INTERVAL '40 days', NOW() - INTERVAL '39 days', NULL, NOW() - INTERVAL '37 days', NOW() - INTERVAL '35 days', NOW() - INTERVAL '40 days', NOW() - INTERVAL '35 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('e3be21eb-37ba-5f74-bcb6-2979a05e2b00', 'c7f2190f-990c-52b6-8fbf-1976e1e4b8f3', '211537c3-87ed-4434-af53-676136b35d00', 'c6b37666-ffe3-4969-9de7-a7eb6ccd2d74', 61087, 6108, 500, 67695, NOW() - INTERVAL '3 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '3 days', NOW() - INTERVAL '0 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('542e9372-7e51-5d18-9224-b9a6747ea6f1', 'e9cbf5c6-3ae4-58fa-9cd3-5ab6b572946d', '211537c3-87ed-4434-af53-676136b35d00', '1904bf76-7d37-4288-bc15-359d2512ac91', 2934, 293, 500, 3727, NOW() - INTERVAL '216 days', NOW() - INTERVAL '215 days', NULL, NOW() - INTERVAL '213 days', NOW() - INTERVAL '211 days', NOW() - INTERVAL '216 days', NOW() - INTERVAL '211 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('34b6258d-1da7-5c56-8b66-5b534ef4c84e', '1035fc33-bafa-5d86-8e29-1b19f85eb22d', '211537c3-87ed-4434-af53-676136b35d00', 'e328c9f7-ea8b-49a7-a798-77bc538e3ffe', 3400, 340, 500, 4240, NOW() - INTERVAL '217 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '217 days', NOW() - INTERVAL '212 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('6865d985-a9f1-5c1e-9c79-9902ca06ecb0', '416abf11-0db9-569f-bbf4-cd375fddb722', '211537c3-87ed-4434-af53-676136b35d00', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 43919, 4391, 500, 48810, NOW() - INTERVAL '218 days', NOW() - INTERVAL '217 days', NULL, NOW() - INTERVAL '215 days', NOW() - INTERVAL '213 days', NOW() - INTERVAL '218 days', NOW() - INTERVAL '213 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('e409b934-692b-5046-93b1-2174d3267a22', 'd42a0147-326f-5004-bf26-c8c549ce3e68', '211537c3-87ed-4434-af53-676136b35d00', 'a66c996c-86b2-41d8-9bdd-9b685fb7c47d', 25478, 2547, 500, 28525, NOW() - INTERVAL '219 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '219 days', NOW() - INTERVAL '214 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('ab87f08b-27ba-57d7-9160-e812c1b16bd4', '79b5f424-8192-5436-be92-cd4de6d106c0', 'c688ffbc-731e-4257-82e9-d34b4712afd6', '4b8f0e2a-1c3d-4a5e-8b7f-2d9c0e1a3b4c', 9353, 935, 500, 10788, NOW() - INTERVAL '267 days', NOW() - INTERVAL '266 days', NULL, NULL, NULL, NOW() - INTERVAL '267 days', NOW() - INTERVAL '262 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('68969bbc-51ed-59cc-8577-d8e3072875de', '992c5d09-776c-5485-813d-bc8bdbfb3c2d', 'c688ffbc-731e-4257-82e9-d34b4712afd6', '1904bf76-7d37-4288-bc15-359d2512ac91', 167, 16, 500, 683, NOW() - INTERVAL '268 days', NOW() - INTERVAL '267 days', NULL, NOW() - INTERVAL '265 days', NOW() - INTERVAL '263 days', NOW() - INTERVAL '268 days', NOW() - INTERVAL '263 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('882c7a27-f923-50d1-a1a3-daf7b1703638', '9b167df6-29b4-5d08-9c36-ac4a01c330d2', 'c688ffbc-731e-4257-82e9-d34b4712afd6', '323dee43-6553-4f9d-a55f-086ad5625eef', 5226, 522, 500, 6248, NOW() - INTERVAL '269 days', NOW() - INTERVAL '268 days', NULL, NULL, NULL, NOW() - INTERVAL '269 days', NOW() - INTERVAL '264 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('3b61e8b1-4203-5d6c-8a9c-3d61d34b0e78', '6e7f2a96-6942-54c9-9824-8258350bfc18', 'c688ffbc-731e-4257-82e9-d34b4712afd6', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 5960, 596, 500, 7056, NOW() - INTERVAL '270 days', NOW() - INTERVAL '269 days', NULL, NOW() - INTERVAL '267 days', NOW() - INTERVAL '265 days', NOW() - INTERVAL '270 days', NOW() - INTERVAL '265 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('0d9bd5bb-31df-5915-ba75-86262fb742dc', 'a22c4d82-3ce1-5c69-a686-d0ef1505ee0e', 'c688ffbc-731e-4257-82e9-d34b4712afd6', 'c6b37666-ffe3-4969-9de7-a7eb6ccd2d74', 7734, 773, 500, 9007, NOW() - INTERVAL '271 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '271 days', NOW() - INTERVAL '266 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('f6e30fd2-863f-5b7f-bdec-aaa27b1450eb', '02b3957c-95a9-5929-aeb7-1a5ffc055614', 'c688ffbc-731e-4257-82e9-d34b4712afd6', '1904bf76-7d37-4288-bc15-359d2512ac91', 2000, 200, 500, 2700, NOW() - INTERVAL '272 days', NOW() - INTERVAL '271 days', NULL, NOW() - INTERVAL '269 days', NOW() - INTERVAL '267 days', NOW() - INTERVAL '272 days', NOW() - INTERVAL '267 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('13415ca8-e21e-57ce-881d-ed645a8bd6dd', '387b43fe-32cc-5d45-ad2a-2748f23f883d', 'c8cc7d69-57aa-44f8-bb07-bf4518cdf98e', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 481561, 48156, 500, 530217, NOW() - INTERVAL '186 days', NOW() - INTERVAL '185 days', NULL, NOW() - INTERVAL '183 days', NOW() - INTERVAL '181 days', NOW() - INTERVAL '186 days', NOW() - INTERVAL '181 days')
ON CONFLICT (id) DO NOTHING;
