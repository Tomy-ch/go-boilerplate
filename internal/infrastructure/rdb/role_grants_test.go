package rdb_test

import (
	"cmp"
	"context"
	"maps"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/config"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/model"
	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	"go-boilerplate/internal/infrastructure/system"
	"go-boilerplate/internal/logging"
	pkgfs "go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/joho/godotenv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/clause"
)

const (
	appRole          = "app_readwrite"
	appLoginRole     = "app"
	appLoginPassword = "app-password"
	testLoginRole    = "app_test"

	readInsertUpdate = "INSERT,SELECT,UPDATE"
	readWrite        = "DELETE,INSERT,SELECT,UPDATE"

	// sample-api:begin
	readOnly         = "SELECT"
	readDelete       = "DELETE,SELECT"
	readInsert       = "INSERT,SELECT"
	readInsertDelete = "DELETE,INSERT,SELECT"
	// sample-api:end

	listGrantsSQL = `SELECT c.relname::text AS relation, COALESCE(string_agg(g.entry, ',' ORDER BY g.entry), '') AS privileges
		FROM pg_class c
		LEFT JOIN LATERAL (
			SELECT concat(CASE WHEN x.grantee = 0 THEN 'PUBLIC ' END, x.privilege_type,
				CASE WHEN x.is_grantable THEN ' WITH GRANT OPTION' END, ' (' || acl.attname || ')') AS entry
			FROM (
				SELECT c.relacl AS items, NULL::name AS attname
				UNION ALL SELECT attacl, attname FROM pg_attribute WHERE attrelid = c.oid
			) acl, aclexplode(acl.items) x
			WHERE x.grantee = 0 OR x.grantee = (SELECT oid FROM pg_roles WHERE rolname = $1)
		) g ON true
		WHERE c.relnamespace = 'public'::regnamespace AND c.relkind IN ('r', 'p', 'v', 'm', 'f', 'S')
		GROUP BY c.oid, c.relname, c.relkind
		HAVING c.relkind <> 'S' OR count(g.entry) > 0`

	readRoleSQL = `SELECT rolcanlogin OR rolsuper OR rolcreatedb OR rolcreaterole OR rolreplication OR rolbypassrls AS privileged,
		EXISTS (SELECT FROM pg_auth_members m WHERE m.member = r.oid) AS inherits
		FROM pg_roles r WHERE rolname = $1`

	readLoginRoleSQL = `WITH RECURSIVE memberships AS (
			SELECT m.roleid, m.admin_option, m.inherit_option FROM pg_auth_members m
			WHERE m.member = (SELECT oid FROM pg_roles WHERE rolname = $1)
			UNION
			SELECT m.roleid, m.admin_option, m.inherit_option FROM pg_auth_members m JOIN memberships ON m.member = memberships.roleid
		)
		SELECT r.rolcanlogin AS can_login,
			r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls AS privileged,
			(SELECT COALESCE(string_agg(concat(g.rolname, CASE WHEN m.admin_option THEN ' ADMIN' END,
				CASE WHEN NOT m.inherit_option THEN ' NOINHERIT' END), ',' ORDER BY g.rolname), '')
				FROM memberships m JOIN pg_roles g ON g.oid = m.roleid) AS memberships,
			EXISTS (SELECT FROM pg_shdepend d WHERE d.refclassid = 'pg_authid'::regclass AND d.refobjid = r.oid
				AND d.dbid IN (0, (SELECT oid FROM pg_database WHERE datname = current_database()))) AS owns_or_granted,
			has_schema_privilege(r.oid, 'public', 'CREATE') AS creates_in_schema,
			has_database_privilege(r.oid, current_database(), 'CREATE') AS creates_in_database
		FROM pg_roles r WHERE r.rolname = $1`

	currentUserSQL = "SELECT current_user::text"

	createProbeSQL          = "CREATE TABLE role_grants_probe (id INT)"
	alterOutboxSQL          = "ALTER TABLE outbox ADD COLUMN role_grants_probe INT"
	dropOutboxSQL           = "DROP TABLE outbox"
	readMigrationHistorySQL = "SELECT version FROM schema_migrations"

	createRoleBlock = "DO $$ BEGIN IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = '" + appRole + "') THEN CREATE ROLE " + appRole + " NOLOGIN; END IF; " +
		"EXCEPTION WHEN duplicate_object OR unique_violation THEN NULL; END $$;"
	existingRoleBlock = "DO $$ BEGIN IF EXISTS (SELECT FROM pg_roles WHERE rolname = '" + appRole + "') THEN END IF; END $$;"
)

var (
	errNotDenied = xerrors.New("拒否されるはずの操作が通りました")
	errRollback  = xerrors.New("試験の書き込みを戻します")

	privilegeStatement = regexp.MustCompile(`(GRANT|REVOKE) ([A-Z, ]+) ON ([a-z_, \n]+) (?:TO|FROM) ` + appRole + `;`)
)

// appGrants は、public の表と、アプリが使う操作です。既に在った表に権限を与える Migration の表は、別の一覧に書きます。
var appGrants = map[string]string{
	"schema_migrations": "",
}

var systemGrants = map[string]string{
	"idempotency_keys":          readWrite,
	"outbox":                    readWrite,
	"realtime_stream_sequences": readInsertUpdate,
}

// sample-api:begin
var sampleGrants = map[string]string{
	"campaign_claims":    readInsertDelete,
	"campaigns":          readInsertUpdate,
	"cart_items":         readWrite,
	"carts":              readWrite,
	"coupons":            readWrite,
	"inquiries":          readInsertUpdate,
	"inquiry_messages":   readInsert,
	"prefectures":        readOnly,
	"product_categories": readOnly,
	"product_images":     readInsertUpdate,
	"product_statuses":   readOnly,
	"products":           readInsertUpdate,
	"purchase_details":   readInsert,
	"purchase_statuses":  readOnly,
	"purchases":          readInsertUpdate,
	"roles":              readOnly,
	"user_identities":    readInsertDelete,
	"user_roles":         readDelete,
	"users":              readWrite,
}

// sample-api:end

type appRoleRow struct {
	Privileged bool
	Inherits   bool
}

type loginRoleRow struct {
	CanLogin          bool
	Privileged        bool
	Memberships       string
	OwnsOrGranted     bool
	CreatesInSchema   bool
	CreatesInDatabase bool
}

type grantStatements struct {
	keyword string
	grants  map[string]string
	rest    string
}

func allGrants() map[string]string {
	grants := maps.Clone(appGrants)
	maps.Copy(grants, systemGrants)
	// sample-api:begin
	maps.Copy(grants, sampleGrants)
	// sample-api:end

	return grants
}

func readGrants(ctx context.Context, t *testing.T, db driver.DatabaseDriver) map[string]string {
	t.Helper()

	var rows []struct {
		Relation   string
		Privileges string
	}
	require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "rdb.test_list_grants"), db).Raw(listGrantsSQL, appRole).Scan(&rows).Error)

	grants := make(map[string]string, len(rows))
	for _, row := range rows {
		grants[row.Relation] = row.Privileges
	}

	return grants
}

func readAppRole(ctx context.Context, t *testing.T, db driver.DatabaseDriver) appRoleRow {
	t.Helper()

	var role appRoleRow
	require.NoError(t, driver.Gorm(driver.WithQueryName(ctx, "rdb.test_read_role"), db).Raw(readRoleSQL, appRole).Take(&role).Error)

	return role
}

// assertGrantMigration は、名前が name で終わる Migration のファイルが、want の権限の文と、want.rest の文だけでできていることを確かめます。
func assertGrantMigration(t *testing.T, name string, want grantStatements) {
	t.Helper()

	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	files, err := filepath.Glob(filepath.Join(filepath.Dir(file), "..", "..", "..", "database", "migrations", "*_"+name))
	require.NoError(t, err)
	require.Len(t, files, 1)
	body, err := pkgfs.OS{}.ReadFile(files[0])
	require.NoError(t, err)

	grants := map[string]string{}
	for _, statement := range privilegeStatement.FindAllStringSubmatch(string(body), -1) {
		assert.Equal(t, want.keyword, statement[1])
		operations := strings.Split(statement[2], ", ")
		slices.Sort(operations)
		for table := range strings.SplitSeq(statement[3], ",") {
			table = strings.TrimSpace(table)
			require.NotContains(t, grants, table)
			grants[table] = strings.Join(operations, ",")
		}
	}

	rest := privilegeStatement.ReplaceAllString(string(body), "")
	assert.Equal(t, want.grants, grants)
	assert.Equal(t, want.rest, strings.Join(strings.Fields(rest), " "))
}

// withinAppTx は、アプリの役割でつないだ専用の接続のトランザクションの中で run を実行し、必ず巻き戻します。
func withinAppTx(t *testing.T, run func(ctx context.Context, db driver.DatabaseDriver) error) error {
	t.Helper()

	asApp := func(in *config.Loader) {
		in.Database.User = appLoginRole
		in.Database.Password = appLoginPassword
	}
	db := testkit.NewObservedTestDB(t, func(testkit.ObservedQuery) {}, asApp)
	manager := driver.NewTransactionManager(
		db, config.NewDatabaseConfig(config.MockConfigForTest(t, asApp)), logging.NewTestLogger(t), system.NewSleeper(),
	)

	err := manager.Do(t.Context(), func(ctx context.Context) error {
		return cmp.Or(run(ctx, db), errRollback)
	})
	if xerrors.Is(err, errRollback) {
		return nil
	}

	return err
}

func requireDenied(t *testing.T, run func(ctx context.Context, db driver.DatabaseDriver) error) {
	t.Helper()

	require.NoError(t, withinAppTx(t, func(ctx context.Context, db driver.DatabaseDriver) error {
		err := run(ctx, db)
		var pgErr *pgconn.PgError
		if xerrors.As(err, &pgErr) && pgErr.Code == "42501" {
			return nil
		}

		return cmp.Or(err, errNotDenied)
	}))
}

func readCurrentUser(ctx context.Context, db driver.DatabaseDriver) (string, error) {
	var user string
	err := driver.Gorm(driver.WithQueryName(ctx, "rdb.test_current_user"), db).Raw(currentUserSQL).Scan(&user).Error

	return user, err
}

func assertConnectsAsApp(t *testing.T, envFile string) {
	t.Helper()

	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	body, err := pkgfs.OS{}.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "..", "env", envFile))
	require.NoError(t, err)
	values, err := godotenv.Unmarshal(string(body))
	require.NoError(t, err)

	assert.Equal(t, appLoginRole, values["DB_USER"])
	assert.Equal(t, appLoginPassword, values["DB_PASSWORD"])
}

func newOutboxRow(t *testing.T) *model.Outbox {
	t.Helper()

	id, err := uuid.New()
	require.NoError(t, err)
	now := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)

	return &model.Outbox{
		MessageID: id, AggregateType: "role_grants", AggregateID: id.String(), EventType: "role_grants.v1",
		Payload: "{}", Headers: "{}", Status: "pending", DeliveryChannel: "http", CreatedAt: now, NextAttemptAt: now,
	}
}

func TestAppRoleGrants(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("public のすべての表で、宣言した操作だけが付いている", func(t *testing.T) {
			t.Parallel()

			db := testkit.NewTestDB(t)
			testkit.NewTestTransactionRunner(t).WithinTx(func(ctx context.Context) {
				assert.Equal(t, allGrants(), readGrants(ctx, t, db),
					"表を足したら、Migration で "+appRole+" に要る操作を GRANT し、appGrants に同じ操作を書くこと。")
			})
		})

		t.Run("基盤の表の Migration は、役割が無いときだけ作り、宣言した操作を与える", func(t *testing.T) {
			t.Parallel()

			assertGrantMigration(t, "grant_app_readwrite_on_system_tables.up.sql", grantStatements{
				keyword: "GRANT",
				grants:  systemGrants,
				rest:    createRoleBlock,
			})
		})

		t.Run("基盤の表の Migration を戻すと、役割が在るときだけ、与えた操作を外し、役割は残す", func(t *testing.T) {
			t.Parallel()

			assertGrantMigration(t, "grant_app_readwrite_on_system_tables.down.sql", grantStatements{
				keyword: "REVOKE",
				grants:  systemGrants,
				rest:    existingRoleBlock,
			})
		})

		// sample-api:begin
		t.Run("サンプルの表の Migration は、宣言した操作だけを与える", func(t *testing.T) {
			t.Parallel()

			assertGrantMigration(t, "grant_app_readwrite_on_sample_tables.up.sql", grantStatements{
				keyword: "GRANT",
				grants:  sampleGrants,
			})
		})

		t.Run("サンプルの表の Migration を戻すと、与えた操作だけを外す", func(t *testing.T) {
			t.Parallel()

			assertGrantMigration(t, "grant_app_readwrite_on_sample_tables.down.sql", grantStatements{
				keyword: "REVOKE",
				grants:  sampleGrants,
			})
		})
		// sample-api:end
	})
}

func TestAppRole(t *testing.T) {
	t.Parallel()

	db := testkit.NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("ログインも管理もできず、ほかの役割の権限を受け継がない", func(t *testing.T) {
			t.Parallel()

			role := readAppRole(t.Context(), t, db)

			assert.False(t, role.Privileged)
			assert.False(t, role.Inherits)
		})
	})
}

func TestAppLoginRole(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("権限の束にだけ入り、自分の権限も所有する物も持たない", func(t *testing.T) {
			t.Parallel()

			var role loginRoleRow
			require.NoError(t, driver.Gorm(driver.WithQueryName(t.Context(), "rdb.test_read_login_role"), testkit.NewTestDB(t)).
				Raw(readLoginRoleSQL, appLoginRole).Take(&role).Error)

			assert.Equal(t, loginRoleRow{CanLogin: true, Memberships: appRole}, role)
		})

		t.Run("アプリの役割でつなぎ、行を足して、ロックを取って読める", func(t *testing.T) {
			t.Parallel()

			testkit.HoldSuiteSerialization(t, testkit.NewTestDB(t))
			require.NoError(t, withinAppTx(t, func(ctx context.Context, db driver.DatabaseDriver) error {
				user, err := readCurrentUser(ctx, db)
				if err != nil {
					return err
				}
				assert.Equal(t, appLoginRole, user)

				q := query.Use(driver.Gorm(ctx, db))
				row := newOutboxRow(t)
				if err := q.Outbox.WithContext(driver.WithQueryName(ctx, "rdb.test_insert_outbox")).Create(row); err != nil {
					return err
				}
				stored, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "rdb.test_lock_outbox")).
					Clauses(clause.Locking{Strength: "UPDATE"}).Where(q.Outbox.ID.Eq(row.ID)).Take()
				if err != nil {
					return err
				}
				assert.Equal(t, row.MessageID, stored.MessageID)

				return nil
			}))
		})

		t.Run("アプリに拒否する TRUNCATE が、試験の役割では通る", func(t *testing.T) {
			t.Parallel()

			requireDenied(t, func(ctx context.Context, db driver.DatabaseDriver) error {
				return testkit.TruncateCascade(ctx, db, "outbox")
			})

			db := testkit.NewTestDB(t)
			testkit.NewTestTransactionRunner(t).WithinTxE(func(ctx context.Context) error {
				user, err := readCurrentUser(ctx, db)
				if err != nil {
					return err
				}
				assert.Equal(t, testLoginRole, user)

				return testkit.TruncateCascade(ctx, db, "outbox")
			})
		})

		t.Run("env/.env は、アプリの役割でつなぐ", func(t *testing.T) {
			t.Parallel()

			assertConnectsAsApp(t, ".env")
		})

		t.Run("env/.env.ci は、アプリの役割でつなぐ", func(t *testing.T) {
			t.Parallel()

			assertConnectsAsApp(t, ".env.ci")
		})

		t.Run("env/.env.dast は、アプリの役割でつなぐ", func(t *testing.T) {
			t.Parallel()

			assertConnectsAsApp(t, ".env.dast")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表を作れない", func(t *testing.T) {
			t.Parallel()

			requireDenied(t, func(ctx context.Context, db driver.DatabaseDriver) error {
				return driver.Gorm(driver.WithQueryName(ctx, "rdb.test_create_probe"), db).Exec(createProbeSQL).Error
			})
		})
		t.Run("表の定義を変えられない", func(t *testing.T) {
			t.Parallel()

			requireDenied(t, func(ctx context.Context, db driver.DatabaseDriver) error {
				return driver.Gorm(driver.WithQueryName(ctx, "rdb.test_alter_outbox"), db).Exec(alterOutboxSQL).Error
			})
		})
		t.Run("表を消せない", func(t *testing.T) {
			t.Parallel()

			requireDenied(t, func(ctx context.Context, db driver.DatabaseDriver) error {
				return driver.Gorm(driver.WithQueryName(ctx, "rdb.test_drop_outbox"), db).Exec(dropOutboxSQL).Error
			})
		})
		t.Run("Migration の履歴を読めない", func(t *testing.T) {
			t.Parallel()

			requireDenied(t, func(ctx context.Context, db driver.DatabaseDriver) error {
				var version int64

				return driver.Gorm(driver.WithQueryName(ctx, "rdb.test_read_migration_history"), db).Raw(readMigrationHistorySQL).Scan(&version).Error
			})
		})
	})
}
