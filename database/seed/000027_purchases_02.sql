INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('25b95f27-be35-5d36-a2c6-a0b62904c4c5', '6b56823a-0fdb-5051-9049-6cb16bae92fa', 'c8cc7d69-57aa-44f8-bb07-bf4518cdf98e', '1904bf76-7d37-4288-bc15-359d2512ac91', 758651, 75865, 500, 835016, NOW() - INTERVAL '187 days', NOW() - INTERVAL '186 days', NULL, NOW() - INTERVAL '184 days', NOW() - INTERVAL '182 days', NOW() - INTERVAL '187 days', NOW() - INTERVAL '182 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('777cd63c-85df-5c1c-9a5e-e309e3901d41', '039a925f-a006-51ee-af1a-587037b6c885', 'eaabee3e-3b7a-4f61-8fa9-030944625e92', '1904bf76-7d37-4288-bc15-359d2512ac91', 9546, 954, 500, 11000, NOW() - INTERVAL '267 days', NOW() - INTERVAL '266 days', NULL, NOW() - INTERVAL '264 days', NOW() - INTERVAL '262 days', NOW() - INTERVAL '267 days', NOW() - INTERVAL '262 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('3eae5cdc-8625-5432-9884-b318dad5e1da', '3ed8ae44-984f-5e0f-98ef-9d7e7fa5d06b', 'eaabee3e-3b7a-4f61-8fa9-030944625e92', 'e328c9f7-ea8b-49a7-a798-77bc538e3ffe', 2000, 200, 500, 2700, NOW() - INTERVAL '268 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '268 days', NOW() - INTERVAL '263 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('ff804417-0a40-5596-9802-48dad75014a8', 'a5dfda7d-a8a8-50dc-b0c0-48cf87cc885e', 'c23845a3-1bd6-5cc9-9aec-c6e824c65a17', 'e9d72547-adfe-48d9-9037-bd1f55d4158b', 4160, 416, 500, 5076, NOW() - INTERVAL '192 days', NULL, NOW() - INTERVAL '191 days', NULL, NULL, NOW() - INTERVAL '192 days', NOW() - INTERVAL '187 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('d9c46720-9ab7-5123-bc62-b98eddc71d64', 'e8444604-f029-5f7d-b95a-678650fd2084', 'c23845a3-1bd6-5cc9-9aec-c6e824c65a17', '5c9a1f3b-2d4e-4b6f-9c8a-3e0d1f2b4c5d', 7614, 761, 500, 8875, NOW() - INTERVAL '193 days', NOW() - INTERVAL '192 days', NULL, NOW() - INTERVAL '190 days', NULL, NOW() - INTERVAL '193 days', NOW() - INTERVAL '188 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('aca9d993-911b-566f-a932-7fecc42d1f5c', '9951d5ba-5b9f-5b16-a278-75d54d2bb0e0', 'c23845a3-1bd6-5cc9-9aec-c6e824c65a17', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 6986, 698, 500, 8184, NOW() - INTERVAL '194 days', NOW() - INTERVAL '193 days', NULL, NOW() - INTERVAL '191 days', NOW() - INTERVAL '189 days', NOW() - INTERVAL '194 days', NOW() - INTERVAL '189 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('a1d29b9f-3de5-5580-8f3b-65c936e82c3f', '129a485d-b886-5e22-97e5-b1278cd1f5aa', '65ecbae0-cab1-57c0-9cd0-34699624342e', 'e9d72547-adfe-48d9-9037-bd1f55d4158b', 333, 33, 500, 866, NOW() - INTERVAL '176 days', NULL, NOW() - INTERVAL '175 days', NULL, NULL, NOW() - INTERVAL '176 days', NOW() - INTERVAL '171 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('d3ae5265-7c94-53bf-aa41-16651adaaa34', '9464f2ab-e1d3-53c8-bfd2-f651306592bb', '65ecbae0-cab1-57c0-9cd0-34699624342e', '5c9a1f3b-2d4e-4b6f-9c8a-3e0d1f2b4c5d', 5094, 509, 500, 6103, NOW() - INTERVAL '177 days', NOW() - INTERVAL '176 days', NULL, NOW() - INTERVAL '174 days', NULL, NOW() - INTERVAL '177 days', NOW() - INTERVAL '172 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('9da0a399-dd1f-50ea-a449-122cc4878956', '4f5247c4-d0a7-5503-b622-b2a2585783f5', '65ecbae0-cab1-57c0-9cd0-34699624342e', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 9494, 949, 500, 10943, NOW() - INTERVAL '178 days', NOW() - INTERVAL '177 days', NULL, NOW() - INTERVAL '175 days', NOW() - INTERVAL '173 days', NOW() - INTERVAL '178 days', NOW() - INTERVAL '173 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('205eb3f7-694f-5bb6-ae31-80bdace8629e', '8c9cff36-5e74-5f57-a453-725269397852', '3c6b7ebc-983e-518a-bbb9-4e287e18c84e', '4b8f0e2a-1c3d-4a5e-8b7f-2d9c0e1a3b4c', 5517, 551, 500, 6568, NOW() - INTERVAL '99 days', NOW() - INTERVAL '98 days', NULL, NULL, NULL, NOW() - INTERVAL '99 days', NOW() - INTERVAL '94 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('318565be-7114-51da-96a8-74af06b52e66', '300ca818-5f89-563f-bbcd-1ea541db887b', '3c6b7ebc-983e-518a-bbb9-4e287e18c84e', '1904bf76-7d37-4288-bc15-359d2512ac91', 2640, 264, 500, 3404, NOW() - INTERVAL '100 days', NOW() - INTERVAL '99 days', NULL, NOW() - INTERVAL '97 days', NOW() - INTERVAL '95 days', NOW() - INTERVAL '100 days', NOW() - INTERVAL '95 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('1f1cb4b3-744b-5253-9ea9-9c4b1469cbc9', '86d25538-24d0-52d1-8ccc-d92071b4f03c', '3c6b7ebc-983e-518a-bbb9-4e287e18c84e', '323dee43-6553-4f9d-a55f-086ad5625eef', 3465, 346, 500, 4311, NOW() - INTERVAL '101 days', NOW() - INTERVAL '100 days', NULL, NULL, NULL, NOW() - INTERVAL '101 days', NOW() - INTERVAL '96 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('6d244eed-f37e-5cf2-867a-73bbbf9b79c9', 'e77190d5-43b9-5647-8c03-0ca2e61f7de9', '1d5b22a9-251d-5317-9bce-2039a364b9a8', 'e328c9f7-ea8b-49a7-a798-77bc538e3ffe', 11147, 1114, 500, 12761, NOW() - INTERVAL '1 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '1 days', NOW() - INTERVAL '0 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('3fbb6e13-38dc-5a18-8711-03013f3154db', 'cc33fc11-675e-59f7-b89e-594a2081d5d0', '1d5b22a9-251d-5317-9bce-2039a364b9a8', 'c6b37666-ffe3-4969-9de7-a7eb6ccd2d74', 11469, 1146, 500, 13115, NOW() - INTERVAL '2 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '2 days', NOW() - INTERVAL '0 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('55c5b5eb-e973-58a2-9fa9-f86b909560a7', '8a0eb36e-db35-5f2f-8b4a-5af015283b05', '1d5b22a9-251d-5317-9bce-2039a364b9a8', '323dee43-6553-4f9d-a55f-086ad5625eef', 18867, 1886, 500, 21253, NOW() - INTERVAL '3 days', NOW() - INTERVAL '2 days', NULL, NULL, NULL, NOW() - INTERVAL '3 days', NOW() - INTERVAL '0 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('47e0fdbc-a529-5059-a10a-2777415fabfa', 'cd394f11-889b-5999-a8ba-91dc077974ee', '1d5b22a9-251d-5317-9bce-2039a364b9a8', '4b8f0e2a-1c3d-4a5e-8b7f-2d9c0e1a3b4c', 2347, 234, 500, 3081, NOW() - INTERVAL '4 days', NOW() - INTERVAL '3 days', NULL, NULL, NULL, NOW() - INTERVAL '4 days', NOW() - INTERVAL '0 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('f9a12bb4-056f-5220-8beb-6caed0031727', '883e5ad7-e74a-54b3-abe9-30f02265b444', '1d5b22a9-251d-5317-9bce-2039a364b9a8', 'a66c996c-86b2-41d8-9bdd-9b685fb7c47d', 8285, 828, 500, 9613, NOW() - INTERVAL '1 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '1 days', NOW() - INTERVAL '0 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('0bd42560-a297-5400-8126-5b1f3eed48c4', 'a3f88780-2ff8-5b57-8cdf-343f82da62f4', '1d5b22a9-251d-5317-9bce-2039a364b9a8', '4b8f0e2a-1c3d-4a5e-8b7f-2d9c0e1a3b4c', 8513, 851, 500, 9864, NOW() - INTERVAL '6 days', NOW() - INTERVAL '5 days', NULL, NULL, NULL, NOW() - INTERVAL '6 days', NOW() - INTERVAL '1 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('4c33f129-e66f-5fc5-b07a-592b4df81b04', 'ff8d0753-6fff-53f1-8d3e-a261934b26d1', '12821ae8-ec9f-5105-8fee-047008a028bc', 'c6b37666-ffe3-4969-9de7-a7eb6ccd2d74', 4360, 436, 500, 5296, NOW() - INTERVAL '426 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '426 days', NOW() - INTERVAL '421 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('83f1f2e9-5608-5153-80bf-bad56af33a7d', '72eb4b7b-930c-59b1-8cf2-5a6c4dd6ddc1', '12821ae8-ec9f-5105-8fee-047008a028bc', '1904bf76-7d37-4288-bc15-359d2512ac91', 4743, 474, 500, 5717, NOW() - INTERVAL '427 days', NOW() - INTERVAL '426 days', NULL, NOW() - INTERVAL '424 days', NOW() - INTERVAL '422 days', NOW() - INTERVAL '427 days', NOW() - INTERVAL '422 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('abc65282-e469-58df-b265-1a5a83db32b3', '44b993e2-d704-5128-bf11-336e23f3a13c', '12821ae8-ec9f-5105-8fee-047008a028bc', 'e328c9f7-ea8b-49a7-a798-77bc538e3ffe', 267, 26, 500, 793, NOW() - INTERVAL '428 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '428 days', NOW() - INTERVAL '423 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('4d813ff9-49b5-5471-a5c1-0fb7347e6024', 'd0b91a6f-8030-57ec-ad4f-a4d408066af7', '12821ae8-ec9f-5105-8fee-047008a028bc', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 3959, 395, 500, 4854, NOW() - INTERVAL '429 days', NOW() - INTERVAL '428 days', NULL, NOW() - INTERVAL '426 days', NOW() - INTERVAL '424 days', NOW() - INTERVAL '429 days', NOW() - INTERVAL '424 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('ee8bed4d-2c34-5896-bb9c-498f211844d0', '7e0670d0-5b58-586c-8d58-90346eb0fe00', '12821ae8-ec9f-5105-8fee-047008a028bc', 'a66c996c-86b2-41d8-9bdd-9b685fb7c47d', 5041, 504, 500, 6045, NOW() - INTERVAL '430 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '430 days', NOW() - INTERVAL '425 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('ef78edac-7e9e-57f2-b6a6-72dbf8af8775', '1143aa23-d589-5c00-bcd6-e4f668f99f6f', '12821ae8-ec9f-5105-8fee-047008a028bc', '1904bf76-7d37-4288-bc15-359d2512ac91', 7906, 790, 500, 9196, NOW() - INTERVAL '431 days', NOW() - INTERVAL '430 days', NULL, NOW() - INTERVAL '428 days', NOW() - INTERVAL '426 days', NOW() - INTERVAL '431 days', NOW() - INTERVAL '426 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('89dc01f8-1bac-5542-a3f2-d0e4e8f33096', 'd76b6318-8782-59fc-91f2-a599667704ca', 'fd8ca491-4ab4-5d97-9dd9-d3ed72b19ed9', 'a66c996c-86b2-41d8-9bdd-9b685fb7c47d', 1254, 125, 500, 1879, NOW() - INTERVAL '374 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '374 days', NOW() - INTERVAL '369 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('c1a6c8bf-76c6-572b-8f91-c5726eb89bce', 'a31b3b46-3a46-574d-bbc0-e69cd413aba3', 'fd8ca491-4ab4-5d97-9dd9-d3ed72b19ed9', 'a66c996c-86b2-41d8-9bdd-9b685fb7c47d', 3811, 381, 500, 4692, NOW() - INTERVAL '3 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '3 days', NOW() - INTERVAL '0 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('b0ae3205-f85d-5ce3-a9ff-b8d6a34a763c', '079dd068-a718-5734-a25b-1b6385635fda', 'fd8ca491-4ab4-5d97-9dd9-d3ed72b19ed9', 'e9d72547-adfe-48d9-9037-bd1f55d4158b', 570, 57, 500, 1127, NOW() - INTERVAL '376 days', NULL, NOW() - INTERVAL '375 days', NULL, NULL, NOW() - INTERVAL '376 days', NOW() - INTERVAL '371 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('8c656d3b-6136-59e0-8968-ac0dfab5fdde', 'ce06c3a2-92af-5935-9f36-d5f51b8c4fb6', '2825fd84-516e-51c8-b20f-89772f255a1d', '1904bf76-7d37-4288-bc15-359d2512ac91', 47601, 4760, 500, 52861, NOW() - INTERVAL '292 days', NOW() - INTERVAL '291 days', NULL, NOW() - INTERVAL '289 days', NOW() - INTERVAL '287 days', NOW() - INTERVAL '292 days', NOW() - INTERVAL '287 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('e851873b-287e-5bdf-b1b4-4e062e7ed8f1', '7bfd8522-816a-5b9d-be02-c4de4c04709c', '2825fd84-516e-51c8-b20f-89772f255a1d', '323dee43-6553-4f9d-a55f-086ad5625eef', 35200, 3520, 500, 39220, NOW() - INTERVAL '293 days', NOW() - INTERVAL '292 days', NULL, NULL, NULL, NOW() - INTERVAL '293 days', NOW() - INTERVAL '288 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('22805716-355b-50ce-bae2-716f46d5fbff', 'f3c25b6e-58b9-5b37-92bb-b5132b3cb5f2', '2825fd84-516e-51c8-b20f-89772f255a1d', '6d0b2a4c-3e5f-4c7a-ad9b-4f1e2a3c5d6e', 33454, 3345, 500, 37299, NOW() - INTERVAL '294 days', NOW() - INTERVAL '293 days', NULL, NOW() - INTERVAL '291 days', NOW() - INTERVAL '289 days', NOW() - INTERVAL '294 days', NOW() - INTERVAL '289 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('4b95200e-4181-5a3b-bdc7-63339c0fbc8f', 'dc58465d-0d84-5c0f-924f-a76c6b7bb70e', '2825fd84-516e-51c8-b20f-89772f255a1d', 'c6b37666-ffe3-4969-9de7-a7eb6ccd2d74', 46588, 4658, 500, 51746, NOW() - INTERVAL '2 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '2 days', NOW() - INTERVAL '0 days')
ON CONFLICT (id) DO NOTHING;
INSERT INTO purchases (id, code, user_id, status_id, subtotal_amount, tax_amount, shipping_fee, total_amount, ordered_at, paid_at, canceled_at, shipped_at, delivered_at, created_at, updated_at) VALUES
    ('f4a35eb6-2473-53c1-ae6f-d117c8577fd0', '3cf6b6ab-c677-59d2-9ac8-e40b3365120f', '239351fa-4bec-556e-9e24-d9337464fe04', 'a66c996c-86b2-41d8-9bdd-9b685fb7c47d', 4534, 453, 500, 5487, NOW() - INTERVAL '163 days', NULL, NULL, NULL, NULL, NOW() - INTERVAL '163 days', NOW() - INTERVAL '158 days')
ON CONFLICT (id) DO NOTHING;
