-- PostgreSQL 固有機能の PoC が使う表。実物の定義から、外部キーと全文検索の索引を除いた写しです。

CREATE TABLE outbox (
    id bigint GENERATED ALWAYS AS IDENTITY,
    message_id uuid DEFAULT gen_random_uuid() NOT NULL,
    aggregate_type text NOT NULL,
    aggregate_id text NOT NULL,
    event_type text NOT NULL,
    payload jsonb NOT NULL,
    headers jsonb DEFAULT '{}'::jsonb NOT NULL,
    status text DEFAULT 'pending'::text NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    last_error text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    published_at timestamp with time zone,
    delivery_channel text NOT NULL,
    ordering_key text,
    ordering_sequence bigint,
    next_attempt_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT outbox_delivery_channel_check CHECK ((delivery_channel = ANY (ARRAY['http'::text, 'realtime'::text]))),
    CONSTRAINT outbox_ordering_pair_check CHECK (((ordering_key IS NULL) = (ordering_sequence IS NULL))),
    CONSTRAINT outbox_status_check CHECK ((status = ANY (ARRAY['pending'::text, 'published'::text, 'dead'::text]))),
    CONSTRAINT outbox_id_primary PRIMARY KEY (id),
    CONSTRAINT outbox_message_id_unique UNIQUE (message_id)
);

CREATE INDEX outbox_dead_idx ON outbox USING btree (id) WHERE (status = 'dead'::text);

CREATE INDEX outbox_ordering_head_idx ON outbox USING btree (ordering_key, ordering_sequence) WHERE ((ordering_key IS NOT NULL) AND (status <> 'published'::text));

CREATE UNIQUE INDEX outbox_ordering_unique_idx ON outbox USING btree (ordering_key, ordering_sequence) WHERE (ordering_key IS NOT NULL);

CREATE INDEX outbox_pending_claim_idx ON outbox USING btree (delivery_channel, id) WHERE (status = 'pending'::text);

CREATE INDEX outbox_published_gc_idx ON outbox USING btree (published_at) WHERE (status = 'published'::text);

CREATE TABLE realtime_stream_sequences (
    stream_id text NOT NULL,
    last_sequence bigint NOT NULL,
    CONSTRAINT realtime_stream_sequences_last_sequence_check CHECK ((last_sequence > 0)),
    CONSTRAINT realtime_stream_sequences_stream_id_primary PRIMARY KEY (stream_id)
);

CREATE TABLE idempotency_keys (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    scope text NOT NULL,
    idempotency_key text NOT NULL,
    request_method text NOT NULL,
    request_path text NOT NULL,
    request_fingerprint bytea NOT NULL,
    status text NOT NULL,
    response_status integer,
    response_payload bytea,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    completed_at timestamp with time zone,
    expires_at timestamp with time zone NOT NULL,
    CONSTRAINT idempotency_keys_status_check CHECK ((status = ANY (ARRAY['claimed'::text, 'completed'::text]))),
    CONSTRAINT idempotency_keys_id_primary PRIMARY KEY (id),
    CONSTRAINT idempotency_keys_scope_key_unique UNIQUE (scope, idempotency_key)
);

CREATE INDEX idempotency_keys_expires_at_idx ON idempotency_keys USING btree (expires_at);

CREATE TABLE products (
    id uuid NOT NULL,
    name character varying(255) NOT NULL,
    description text,
    price numeric NOT NULL,
    quantity integer NOT NULL,
    stock_warning_threshold integer,
    status_id uuid NOT NULL,
    category_id uuid NOT NULL,
    published_at timestamp with time zone,
    lock_version integer DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    discontinued_at timestamp with time zone,
    CONSTRAINT products_id_primary PRIMARY KEY (id)
);

CREATE INDEX products_category_id_idx ON products USING btree (category_id);

CREATE INDEX products_created_at_id_idx ON products USING btree (created_at DESC, id DESC) INCLUDE (price, quantity);

CREATE INDEX products_discontinued_at_idx ON products USING btree (discontinued_at) WHERE (discontinued_at IS NOT NULL);

CREATE INDEX products_low_stock_quantity_id_idx ON products USING btree (quantity, id) WHERE (stock_warning_threshold IS NOT NULL);

CREATE INDEX products_published_at_id_idx ON products USING btree (published_at DESC, id DESC) INCLUDE (price, quantity) WHERE (published_at IS NOT NULL);

CREATE INDEX products_status_id_idx ON products USING btree (status_id);

CREATE TABLE product_images (
    id uuid NOT NULL,
    product_id uuid NOT NULL,
    image_path text NOT NULL,
    display_sort smallint NOT NULL,
    deleted_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT product_images_id_primary PRIMARY KEY (id)
);

CREATE UNIQUE INDEX product_images_product_id_display_sort_unique ON product_images USING btree (product_id, display_sort) WHERE (deleted_at IS NULL);

CREATE TABLE users (
    id uuid NOT NULL,
    first_name character varying(100) NOT NULL,
    last_name character varying(100) NOT NULL,
    email character varying(100) NOT NULL,
    phone character varying(20) NOT NULL,
    prefecture_id uuid NOT NULL,
    city character varying(100) NOT NULL,
    street character varying(255) NOT NULL,
    building character varying(255),
    postal_code character varying(8) NOT NULL,
    deleted_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    search_text text GENERATED ALWAYS AS ((((((((((((((((COALESCE(first_name, ''::character varying))::text || ' '::text) || (COALESCE(last_name, ''::character varying))::text) || ' '::text) || (COALESCE(email, ''::character varying))::text) || ' '::text) || (COALESCE(phone, ''::character varying))::text) || ' '::text) || (COALESCE(city, ''::character varying))::text) || ' '::text) || (COALESCE(street, ''::character varying))::text) || ' '::text) || (COALESCE(building, ''::character varying))::text) || ' '::text) || (COALESCE(postal_code, ''::character varying))::text)) STORED,
    CONSTRAINT users_email_unique UNIQUE (email),
    CONSTRAINT users_id_primary PRIMARY KEY (id)
);

CREATE TABLE carts (
    id uuid NOT NULL,
    user_id uuid,
    session_token text,
    expires_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT carts_owner_exclusive CHECK (((user_id IS NULL) <> (session_token IS NULL))),
    CONSTRAINT carts_id_primary PRIMARY KEY (id),
    CONSTRAINT carts_session_token_unique UNIQUE (session_token),
    CONSTRAINT carts_user_id_unique UNIQUE (user_id)
);

CREATE INDEX carts_expires_at_index ON carts USING btree (expires_at);

CREATE TABLE cart_items (
    id uuid NOT NULL,
    cart_id uuid NOT NULL,
    product_id uuid NOT NULL,
    quantity integer NOT NULL,
    last_seen_price numeric,
    added_at timestamp with time zone DEFAULT now() NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT cart_items_quantity_positive CHECK ((quantity >= 1)),
    CONSTRAINT cart_items_cart_id_product_id_unique UNIQUE (cart_id, product_id),
    CONSTRAINT cart_items_id_primary PRIMARY KEY (id)
);

CREATE TABLE purchases (
    id uuid NOT NULL,
    code character varying(50) NOT NULL,
    user_id uuid NOT NULL,
    status_id uuid NOT NULL,
    subtotal_amount bigint NOT NULL,
    tax_amount bigint NOT NULL,
    shipping_fee bigint NOT NULL,
    total_amount bigint NOT NULL,
    ordered_at timestamp with time zone DEFAULT now() NOT NULL,
    paid_at timestamp with time zone,
    canceled_at timestamp with time zone,
    shipped_at timestamp with time zone,
    delivered_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    coupon_id uuid,
    discount_amount bigint DEFAULT 0 NOT NULL,
    CONSTRAINT purchases_code_unique UNIQUE (code),
    CONSTRAINT purchases_id_primary PRIMARY KEY (id)
);

CREATE INDEX purchases_coupon_id_idx ON purchases USING btree (coupon_id) WHERE (coupon_id IS NOT NULL);

CREATE INDEX purchases_user_id_ordered_at_id_idx ON purchases USING btree (user_id, ordered_at DESC, id DESC);

CREATE TABLE purchase_details (
    id uuid NOT NULL,
    purchase_id uuid NOT NULL,
    product_id uuid NOT NULL,
    quantity integer NOT NULL,
    unit_price numeric NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT purchase_details_id_primary PRIMARY KEY (id)
);

CREATE INDEX purchase_details_purchase_id_idx ON purchase_details USING btree (purchase_id);

-- 実物の表に無い型を確かめるための表。
CREATE TYPE sample_kind AS ENUM ('draft', 'active', 'closed');

CREATE TABLE type_samples (
    id uuid NOT NULL,
    amount numeric(38, 18),
    occurred_at timestamp with time zone,
    occurred_on date,
    kind sample_kind,
    doc jsonb,
    raw bytea,
    uuids uuid[],
    texts text[],
    smalls smallint[],
    default_integer integer DEFAULT 7,
    default_boolean boolean DEFAULT true,
    default_text text DEFAULT 'default',
    source text,
    source_upper text GENERATED ALWAYS AS (upper(source)) STORED,
    CONSTRAINT type_samples_id_primary PRIMARY KEY (id)
);
