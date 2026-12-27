-- PostgreSQL 固有機能の PoC が使う表。実物の定義から、外部キーと全文検索の索引を除いた写しです。索引は indexes.sql にあります。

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

CREATE TABLE product_statuses (
    id uuid NOT NULL,
    name character varying(100) NOT NULL,
    code smallint NOT NULL,
    sort_key smallint NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT product_statuses_code_unique UNIQUE (code),
    CONSTRAINT product_statuses_id_primary PRIMARY KEY (id),
    CONSTRAINT product_statuses_name_unique UNIQUE (name),
    CONSTRAINT product_statuses_sort_key_unique UNIQUE (sort_key)
);

CREATE TABLE product_categories (
    id uuid NOT NULL,
    name character varying(100) NOT NULL,
    code smallint NOT NULL,
    sort_key smallint NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT product_categories_code_unique UNIQUE (code),
    CONSTRAINT product_categories_id_primary PRIMARY KEY (id),
    CONSTRAINT product_categories_name_unique UNIQUE (name),
    CONSTRAINT product_categories_sort_key_unique UNIQUE (sort_key)
);

CREATE TABLE purchase_statuses (
    id uuid NOT NULL,
    name character varying(100) NOT NULL,
    code smallint NOT NULL,
    sort_key smallint NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT purchase_statuses_code_unique UNIQUE (code),
    CONSTRAINT purchase_statuses_id_primary PRIMARY KEY (id),
    CONSTRAINT purchase_statuses_name_unique UNIQUE (name),
    CONSTRAINT purchase_statuses_sort_key_unique UNIQUE (sort_key)
);

CREATE TABLE coupons (
    id uuid NOT NULL,
    user_id uuid NOT NULL,
    discount_kind smallint NOT NULL,
    discount_value numeric NOT NULL,
    scope_kind smallint NOT NULL,
    scope_target_id uuid,
    expires_at timestamp with time zone NOT NULL,
    used_at timestamp with time zone,
    issued_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    min_purchase_amount bigint,
    discount_max_amount bigint,
    usable_from timestamp with time zone,
    CONSTRAINT coupons_id_primary PRIMARY KEY (id)
);

-- 型と既定値の扱いを確かめるための表。実物の表の写しではありません。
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

-- COPY と、同じ tx であることを確かめるための表。書いた接続と tx を、既定値で残す。
CREATE TABLE copy_samples (
    id integer NOT NULL,
    stage text NOT NULL,
    backend_pid integer DEFAULT pg_backend_pid() NOT NULL,
    xact_id text DEFAULT (pg_current_xact_id())::text NOT NULL,
    CONSTRAINT copy_samples_id_primary PRIMARY KEY (id)
);
