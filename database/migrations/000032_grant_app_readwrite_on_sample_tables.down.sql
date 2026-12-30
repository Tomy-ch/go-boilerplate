REVOKE SELECT, INSERT, UPDATE, DELETE ON cart_items, carts, coupons, users FROM app_readwrite;
REVOKE SELECT, INSERT, UPDATE ON campaigns, inquiries, product_images, products, purchases FROM app_readwrite;
REVOKE SELECT, INSERT, DELETE ON campaign_claims, user_identities FROM app_readwrite;
REVOKE SELECT, INSERT ON inquiry_messages, purchase_details FROM app_readwrite;
REVOKE SELECT, DELETE ON user_roles FROM app_readwrite;
REVOKE SELECT ON prefectures, product_categories, product_statuses, purchase_statuses, roles FROM app_readwrite;
