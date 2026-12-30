-- 手元と CI の役割を作り、つないでいるデータベースと表の持ち主を app_owner に移す。何度流しても同じ結果になる。
-- 管理者の役割で流す。資格情報は手元と CI だけの物で、ほかの環境では使わない。
DO $$
DECLARE
    bundle_role CONSTANT TEXT := 'app_readwrite';
    owner_role CONSTANT TEXT := 'app_owner';
    app_table RECORD;
    mismatched TEXT;
BEGIN
    IF current_database() IN ('postgres', 'template0', 'template1') THEN
        RAISE EXCEPTION '管理用のデータベースの持ち主は移しません: %', current_database();
    END IF;

    -- 役割は全データベースに共通なので、別のデータベースで同時に流れる同じ処理を待つ。advisory lock はデータベースごとで、効かない。
    LOCK TABLE pg_catalog.pg_authid IN SHARE ROW EXCLUSIVE MODE;

    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = bundle_role) THEN
        CREATE ROLE app_readwrite NOLOGIN;
    END IF;
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = owner_role) THEN
        CREATE ROLE app_owner LOGIN PASSWORD 'app-owner-password';
    END IF;
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'app') THEN
        CREATE ROLE app LOGIN PASSWORD 'app-password' IN ROLE app_readwrite;
    END IF;
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'app_test') THEN
        CREATE ROLE app_test LOGIN CREATEDB PASSWORD 'app-test-password' IN ROLE app_owner;
    END IF;

    -- 同じ名前の役割が先に在ると、上の作成は何もしない。権限の広い役割でアプリが動くのを防ぐ。
    SELECT string_agg(expected.name, ', ') INTO mismatched
    FROM (VALUES
        (bundle_role, FALSE, FALSE, ''),
        (owner_role, TRUE, FALSE, ''),
        ('app', TRUE, FALSE, bundle_role),
        ('app_test', TRUE, TRUE, owner_role)
    ) AS expected (name, can_login, can_create_db, member_of)
    INNER JOIN pg_roles AS r ON expected.name = r.rolname
    WHERE (r.rolcanlogin, r.rolcreatedb) <> (expected.can_login, expected.can_create_db)
        OR r.rolsuper OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls OR NOT r.rolinherit
        OR expected.member_of <> (
            SELECT coalesce(string_agg(
                concat(g.rolname, CASE WHEN m.admin_option THEN ' ADMIN' END, CASE WHEN NOT m.inherit_option THEN ' NOINHERIT' END),
                ',' ORDER BY g.rolname
            ), '')
            FROM pg_auth_members AS m INNER JOIN pg_roles AS g ON m.roleid = g.oid
            WHERE m.member = r.oid
        );
    IF mismatched IS NOT NULL THEN
        RAISE EXCEPTION '既に在る役割の属性か所属が、手元と CI の物と違います: %', mismatched;
    END IF;

    IF
        has_schema_privilege('app', 'public', 'CREATE')
        OR has_database_privilege('app', current_database(), 'CREATE')
        OR EXISTS (
            SELECT FROM pg_shdepend AS d
            WHERE d.refclassid = 'pg_authid'::regclass AND d.refobjid = 'app'::regrole
                AND d.dbid IN (0, (SELECT oid FROM pg_database WHERE datname = current_database()))
        )
    THEN
        RAISE EXCEPTION '役割 app が、app_readwrite の外で権限か所有する物を持っています';
    END IF;

    EXECUTE format('ALTER DATABASE %I OWNER TO app_owner', current_database());
    FOR app_table IN
        SELECT c.oid::regclass AS name
        FROM pg_class AS c
        WHERE c.relnamespace = 'public'::regnamespace
            AND c.relkind IN ('r', 'p')
            AND c.relowner <> owner_role::regrole
    LOOP
        EXECUTE format('ALTER TABLE %s OWNER TO app_owner', app_table.name);
    END LOOP;
END
$$;

CREATE EXTENSION IF NOT EXISTS pg_trgm;
