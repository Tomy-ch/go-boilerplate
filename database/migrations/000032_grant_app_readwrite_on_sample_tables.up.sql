GRANT SELECT ON prefectures, product_categories, product_statuses, purchase_statuses, roles TO app_readwrite;
GRANT SELECT, DELETE ON user_roles TO app_readwrite;
GRANT SELECT, INSERT ON inquiry_messages, purchase_details TO app_readwrite;
GRANT SELECT, INSERT, DELETE ON campaign_claims, user_identities TO app_readwrite;
GRANT SELECT, INSERT, UPDATE ON campaigns, inquiries, product_images, products, purchases TO app_readwrite;
GRANT SELECT, INSERT, UPDATE, DELETE ON cart_items, carts, coupons, users TO app_readwrite;
