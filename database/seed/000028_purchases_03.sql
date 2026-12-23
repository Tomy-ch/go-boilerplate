INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('5d88cc3d-41d0-522c-98c1-c74192838053', 'dc5bc040-e2a4-5c51-a90d-d702c1798ba7', '239351fa-4bec-556e-9e24-d9337464fe04', '1904bf76-7d37-4288-bc15-359d2512ac91', 999, 99, 500, 1598, NOW() - INTERVAL '164 days', NOW() - INTERVAL '163 days', NULL, NOW() - INTERVAL '161 days', NOW() - INTERVAL '159 days', NOW() - INTERVAL '164 days', NOW() - INTERVAL '159 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('1c8841aa-daf7-51ed-8f9a-2f7d449a215c', '5e2a29ff-1c02-5c87-99ac-53b3cbe09ab0', '239351fa-4bec-556e-9e24-d9337464fe04', '323dee43-6553-4f9d-a55f-086ad5625eef', 1000, 100, 500, 1600, NOW() - INTERVAL '1 days', NOW() - INTERVAL '0 days', NULL, NULL, NULL, NOW() - INTERVAL '1 days', NOW() - INTERVAL '0 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('09dc182e-5361-5f88-bd71-e982e5694bc1', '4f958bc3-470c-58e7-973c-a59f4ac221ca', '239351fa-4bec-556e-9e24-d9337464fe04', '5c9a1f3b-2d4e-4b6f-9c8a-3e0d1f2b4c5d', 1668, 166, 500, 2334, NOW() - INTERVAL '166 days', NOW() - INTERVAL '165 days', NULL, NOW() - INTERVAL '163 days', NULL, NOW() - INTERVAL '166 days', NOW() - INTERVAL '161 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('a22c738c-c5b7-50b5-b0b6-b8ecdb5da95f', 'fc5c79e4-a3dc-5960-a9cb-61a4fc3237b9', '239351fa-4bec-556e-9e24-d9337464fe04', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 14160, 1416, 500, 16076, NOW() - INTERVAL '167 days', NOW() - INTERVAL '166 days', NULL, NOW() - INTERVAL '164 days', NOW() - INTERVAL '162 days', NOW() - INTERVAL '167 days', NOW() - INTERVAL '162 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('f9f34bee-bb5f-5095-848c-6935f070f566', '536ffc8d-3e15-5d8f-a78c-bccd1a845afb', '78444f50-4d29-5fd9-b601-62d1994bb589', 'e328c9f7-ea8b-49a7-a798-77bc538e3ffe', 20260, 2026, 500, 22786, NOW() - INTERVAL '0 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '0 days', NOW() - INTERVAL '0 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('004b1435-384d-50a3-848c-b25ebd0f3899', '2f8739d0-a82e-56a5-aee7-9a2d8c04b33a', '78444f50-4d29-5fd9-b601-62d1994bb589', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 42720, 4272, 500, 47492, NOW() - INTERVAL '306 days', NOW() - INTERVAL '305 days', NULL, NOW() - INTERVAL '303 days', NOW() - INTERVAL '301 days', NOW() - INTERVAL '306 days', NOW() - INTERVAL '301 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('3406a387-6053-5cb0-af5f-edb0e956b290', 'f431687c-4523-5f88-b489-7f51172a3113', '78444f50-4d29-5fd9-b601-62d1994bb589', 'a66c996c-86b2-41d8-9bdd-9b685fb7c47d', 78892, 7889, 500, 87281, NOW() - INTERVAL '307 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '307 days', NOW() - INTERVAL '302 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('0934fdec-196f-5226-996d-a844bb7f41a2', '56f588ee-74c8-51ac-be7a-90eca12add1e', '78444f50-4d29-5fd9-b601-62d1994bb589', '1904bf76-7d37-4288-bc15-359d2512ac91', 1660, 166, 500, 2326, NOW() - INTERVAL '308 days', NOW() - INTERVAL '307 days', NULL, NOW() - INTERVAL '305 days', NOW() - INTERVAL '303 days', NOW() - INTERVAL '308 days', NOW() - INTERVAL '303 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('e6a2cbb7-ca89-5ac0-ac9d-509a736364bb', '0ea8a635-26fd-58d7-8c3e-9092e36009fa', '78444f50-4d29-5fd9-b601-62d1994bb589', 'e9d72547-adfe-48d9-9037-bd1f55d4158b', 32585, 3258, 500, 36343, NOW() - INTERVAL '309 days', NULL, NOW() - INTERVAL '308 days', NULL, NULL, NOW() - INTERVAL '309 days', NOW() - INTERVAL '304 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('38f2e296-82b4-5522-9d1c-7ffba78bc9a2', '7b124d05-e54b-5e7d-b225-0cb7efbe1ce1', '78444f50-4d29-5fd9-b601-62d1994bb589', '5c9a1f3b-2d4e-4b6f-9c8a-3e0d1f2b4c5d', 17814, 1781, 500, 20095, NOW() - INTERVAL '310 days', NOW() - INTERVAL '309 days', NULL, NOW() - INTERVAL '307 days', NULL, NOW() - INTERVAL '310 days', NOW() - INTERVAL '305 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('2d0c5bf2-5024-5983-ab12-4aad252d22eb', '1263c136-3fdc-56ac-ad3f-ccd6b563a262', '4b150976-de4c-59fa-8d79-f43cd2f2cec4', 'c6b37666-ffe3-4969-9de7-a7eb6ccd2d74', 28427, 2842, 500, 31769, NOW() - INTERVAL '359 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '359 days', NOW() - INTERVAL '354 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('a4ac9a0c-dd21-59d4-adee-6948d57bc85f', 'ef00ae15-c2f3-5b1a-b9f0-d07b4401fbb1', '4b150976-de4c-59fa-8d79-f43cd2f2cec4', '1904bf76-7d37-4288-bc15-359d2512ac91', 2654, 265, 500, 3419, NOW() - INTERVAL '360 days', NOW() - INTERVAL '359 days', NULL, NOW() - INTERVAL '357 days', NOW() - INTERVAL '355 days', NOW() - INTERVAL '360 days', NOW() - INTERVAL '355 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('16c21948-2ac9-5386-bb1f-7683a72cb39c', 'bea922a7-f5af-5f16-bf78-6b250ee29cf7', '4b150976-de4c-59fa-8d79-f43cd2f2cec4', 'e328c9f7-ea8b-49a7-a798-77bc538e3ffe', 12533, 1253, 500, 14286, NOW() - INTERVAL '361 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '361 days', NOW() - INTERVAL '356 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('dcbfb6cf-7bd5-5e1c-926c-1d1610558219', '4ba7f68a-3df1-5493-b798-b6f6e64e754e', '4b150976-de4c-59fa-8d79-f43cd2f2cec4', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 94061, 9406, 500, 103967, NOW() - INTERVAL '362 days', NOW() - INTERVAL '361 days', NULL, NOW() - INTERVAL '359 days', NOW() - INTERVAL '357 days', NOW() - INTERVAL '362 days', NOW() - INTERVAL '357 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('ccf002c1-78fd-5fb2-85de-2f5fd13ed755', '08deb502-ead6-5b53-b0bf-c2a115240a0b', '4b150976-de4c-59fa-8d79-f43cd2f2cec4', 'a66c996c-86b2-41d8-9bdd-9b685fb7c47d', 51122, 5112, 500, 56734, NOW() - INTERVAL '363 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '363 days', NOW() - INTERVAL '358 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('5c7f0cbd-6088-523f-b1cd-e9f8911696f9', '11f19d44-e8c6-5948-8889-de3d3308bc36', '4b150976-de4c-59fa-8d79-f43cd2f2cec4', '1904bf76-7d37-4288-bc15-359d2512ac91', 7980, 798, 500, 9278, NOW() - INTERVAL '364 days', NOW() - INTERVAL '363 days', NULL, NOW() - INTERVAL '361 days', NOW() - INTERVAL '359 days', NOW() - INTERVAL '364 days', NOW() - INTERVAL '359 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('4b561e10-247a-5aae-ac41-4f90f2df991f', '4c46ae14-81d7-574d-846a-985c4df0e407', 'afce6709-93bd-52ff-af81-0b39c9ea27ed', '1904bf76-7d37-4288-bc15-359d2512ac91', 5720, 572, 500, 6792, NOW() - INTERVAL '480 days', NOW() - INTERVAL '479 days', NULL, NOW() - INTERVAL '477 days', NOW() - INTERVAL '475 days', NOW() - INTERVAL '480 days', NOW() - INTERVAL '475 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('1cb8114d-dd7a-57da-b23e-3bda4b12a049', '336f858c-500e-5d5b-a235-a67a7d4ae7e2', 'afce6709-93bd-52ff-af81-0b39c9ea27ed', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 29186, 2918, 500, 32604, NOW() - INTERVAL '481 days', NOW() - INTERVAL '480 days', NULL, NOW() - INTERVAL '478 days', NOW() - INTERVAL '476 days', NOW() - INTERVAL '481 days', NOW() - INTERVAL '476 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('825b0c8d-b658-5fa0-a7f3-18dddc465b1e', '4e0a5587-3bca-51fd-b413-40e834b79923', 'afce6709-93bd-52ff-af81-0b39c9ea27ed', '5c9a1f3b-2d4e-4b6f-9c8a-3e0d1f2b4c5d', 24227, 2422, 500, 27149, NOW() - INTERVAL '482 days', NOW() - INTERVAL '481 days', NULL, NOW() - INTERVAL '479 days', NULL, NOW() - INTERVAL '482 days', NOW() - INTERVAL '477 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('a4222843-465e-534f-92ef-e68d008366f1', '73721fe2-b682-5b5c-ae07-002c967719bb', 'afce6709-93bd-52ff-af81-0b39c9ea27ed', '4b8f0e2a-1c3d-4a5e-8b7f-2d9c0e1a3b4c', 48999, 4899, 500, 54398, NOW() - INTERVAL '483 days', NOW() - INTERVAL '482 days', NULL, NULL, NULL, NOW() - INTERVAL '483 days', NOW() - INTERVAL '478 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('beaae435-2e2b-51d4-b48f-c4d2469a706b', '77c43d0b-f748-5544-b050-511b6d449327', 'afce6709-93bd-52ff-af81-0b39c9ea27ed', '1904bf76-7d37-4288-bc15-359d2512ac91', 9066, 906, 500, 10472, NOW() - INTERVAL '484 days', NOW() - INTERVAL '483 days', NULL, NOW() - INTERVAL '481 days', NOW() - INTERVAL '479 days', NOW() - INTERVAL '484 days', NOW() - INTERVAL '479 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('93d21c7f-d1e7-5415-84e3-087def7a2c66', '0377fb5e-8a50-51f7-bece-da0fe7d4eb18', '76f87f1f-657a-5aa6-99e2-16a66edd3725', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 5983, 598, 500, 7081, NOW() - INTERVAL '422 days', NOW() - INTERVAL '421 days', NULL, NOW() - INTERVAL '419 days', NOW() - INTERVAL '417 days', NOW() - INTERVAL '422 days', NOW() - INTERVAL '417 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('9f812e80-dd93-5a53-90be-2c8fd700fbfc', '1d643b71-51e5-5eca-93cd-a38526e77cbc', '76f87f1f-657a-5aa6-99e2-16a66edd3725', 'c6b37666-ffe3-4969-9de7-a7eb6ccd2d74', 8957, 895, 500, 10352, NOW() - INTERVAL '423 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '423 days', NOW() - INTERVAL '418 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('86a283f0-181a-5951-a35f-e2b3dca03da9', 'd9132625-b172-5dea-b852-63a8d35152f9', '76f87f1f-657a-5aa6-99e2-16a66edd3725', '1904bf76-7d37-4288-bc15-359d2512ac91', 333, 33, 500, 866, NOW() - INTERVAL '424 days', NOW() - INTERVAL '423 days', NULL, NOW() - INTERVAL '421 days', NOW() - INTERVAL '419 days', NOW() - INTERVAL '424 days', NOW() - INTERVAL '419 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('636478b8-4f20-506a-84d1-d00e95d5d038', '142b3064-1b58-5efd-8cf2-22c5144b7527', '826bbb60-5f49-5560-a6a9-45b61f7351c7', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 2107, 210, 500, 2817, NOW() - INTERVAL '391 days', NOW() - INTERVAL '390 days', NULL, NOW() - INTERVAL '388 days', NOW() - INTERVAL '386 days', NOW() - INTERVAL '391 days', NOW() - INTERVAL '386 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('ec3eb2d1-5cde-5399-9a6d-43b0d459529b', '4656c2c5-e208-5686-b62e-7968e1e92225', '826bbb60-5f49-5560-a6a9-45b61f7351c7', '1904bf76-7d37-4288-bc15-359d2512ac91', 156, 15, 500, 671, NOW() - INTERVAL '392 days', NOW() - INTERVAL '391 days', NULL, NOW() - INTERVAL '389 days', NOW() - INTERVAL '387 days', NOW() - INTERVAL '392 days', NOW() - INTERVAL '387 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('f90276c4-a4c8-5be2-ab08-8760bb7199c7', '3b595e43-8646-5250-b2a0-ef26f2dcf56b', '826bbb60-5f49-5560-a6a9-45b61f7351c7', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 2705, 270, 500, 3475, NOW() - INTERVAL '393 days', NOW() - INTERVAL '392 days', NULL, NOW() - INTERVAL '390 days', NOW() - INTERVAL '388 days', NOW() - INTERVAL '393 days', NOW() - INTERVAL '388 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('b78602cc-fa6d-5e8b-a37a-a575324e64c8', '40107b0b-315c-5e23-8a01-b2df80677fe1', '18696a36-04a2-5d93-94d0-8e51d3abf45e', '323dee43-6553-4f9d-a55f-086ad5625eef', 11866, 1186, 500, 13552, NOW() - INTERVAL '0 days', NOW() - INTERVAL '0 days', NULL, NULL, NULL, NOW() - INTERVAL '0 days', NOW() - INTERVAL '0 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('1e6625a4-2d6b-58fa-847b-e6aa4511865d', '729660cb-b353-5d77-951e-2b02b88d06bb', '18696a36-04a2-5d93-94d0-8e51d3abf45e', '5c9a1f3b-2d4e-4b6f-9c8a-3e0d1f2b4c5d', 403934, 40393, 500, 444827, NOW() - INTERVAL '286 days', NOW() - INTERVAL '285 days', NULL, NOW() - INTERVAL '283 days', NULL, NOW() - INTERVAL '286 days', NOW() - INTERVAL '281 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('85389ccf-0065-5283-892a-efcd013beca4', 'bdd515a8-e5cb-5b8e-938b-aa62729c6b04', '18696a36-04a2-5d93-94d0-8e51d3abf45e', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 409994, 40999, 500, 451493, NOW() - INTERVAL '287 days', NOW() - INTERVAL '286 days', NULL, NOW() - INTERVAL '284 days', NOW() - INTERVAL '282 days', NOW() - INTERVAL '287 days', NOW() - INTERVAL '282 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('f2c32aca-4a20-5d49-8894-bcf376ef8740', '7006a688-6d71-5a5a-ac5c-1f77fbe9ad93', '18696a36-04a2-5d93-94d0-8e51d3abf45e', '1904bf76-7d37-4288-bc15-359d2512ac91', 50001, 5000, 500, 55501, NOW() - INTERVAL '288 days', NOW() - INTERVAL '287 days', NULL, NOW() - INTERVAL '285 days', NOW() - INTERVAL '283 days', NOW() - INTERVAL '288 days', NOW() - INTERVAL '283 days')
ON CONFLICT (id) DO NOTHING;
