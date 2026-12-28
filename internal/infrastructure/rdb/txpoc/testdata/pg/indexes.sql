-- schema.sql の表の索引です。

CREATE INDEX outbox_dead_idx ON outbox USING btree (id) WHERE (status = 'dead'::text);

CREATE INDEX outbox_ordering_head_idx ON outbox USING btree (ordering_key, ordering_sequence) WHERE ((ordering_key IS NOT NULL) AND (status <> 'published'::text));

CREATE UNIQUE INDEX outbox_ordering_unique_idx ON outbox USING btree (ordering_key, ordering_sequence) WHERE (ordering_key IS NOT NULL);

CREATE INDEX outbox_pending_claim_idx ON outbox USING btree (delivery_channel, id) WHERE (status = 'pending'::text);

CREATE INDEX outbox_pending_oldest_idx ON outbox USING btree (delivery_channel, created_at) WHERE (status = 'pending'::text);

CREATE INDEX outbox_published_gc_idx ON outbox USING btree (published_at) WHERE (status = 'published'::text);

CREATE INDEX idempotency_keys_expires_at_idx ON idempotency_keys USING btree (expires_at);

CREATE INDEX products_category_id_idx ON products USING btree (category_id);

CREATE INDEX products_created_at_id_idx ON products USING btree (created_at DESC, id DESC) INCLUDE (price, quantity);

CREATE INDEX products_discontinued_at_idx ON products USING btree (discontinued_at) WHERE (discontinued_at IS NOT NULL);

CREATE INDEX products_low_stock_quantity_id_idx ON products USING btree (quantity, id) WHERE (stock_warning_threshold IS NOT NULL);

CREATE INDEX products_published_at_id_idx ON products USING btree (published_at DESC, id DESC) INCLUDE (price, quantity) WHERE (published_at IS NOT NULL);

CREATE INDEX products_status_id_idx ON products USING btree (status_id);

CREATE UNIQUE INDEX product_images_product_id_display_sort_unique ON product_images USING btree (product_id, display_sort) WHERE (deleted_at IS NULL);

CREATE INDEX carts_expires_at_index ON carts USING btree (expires_at);

CREATE INDEX purchases_coupon_id_idx ON purchases USING btree (coupon_id) WHERE (coupon_id IS NOT NULL);

CREATE INDEX purchases_user_id_ordered_at_id_idx ON purchases USING btree (user_id, ordered_at DESC, id DESC);

CREATE INDEX purchase_details_purchase_id_idx ON purchase_details USING btree (purchase_id);

CREATE INDEX coupons_user_id_idx ON coupons USING btree (user_id);
