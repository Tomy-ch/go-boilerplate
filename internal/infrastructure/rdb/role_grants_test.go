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

	"go-boilerplate/internal/infrastructure/rdb/dao/gen/system/query"
	"go-boilerplate/internal/infrastructure/rdb/driver"
	"go-boilerplate/internal/infrastructure/rdb/testkit"
	pkgfs "go-boilerplate/pkg/fs"
	"go-boilerplate/pkg/xerrors"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	appRole = "app_readwrite"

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

func requireDenied(t *testing.T, db driver.DatabaseDriver, run func(context.Context) error) {
	t.Helper()

	testkit.NewTestTransactionRunner(t).WithinTxE(func(ctx context.Context) error {
		if err := testkit.SetLocal(ctx, db, testkit.LocalSetting{Name: "role", Value: appRole}); err != nil {
			return err
		}

		err := run(ctx)
		var pgErr *pgconn.PgError
		if xerrors.As(err, &pgErr) && pgErr.Code == "42501" {
			return nil
		}

		return cmp.Or(err, errNotDenied)
	})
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

		t.Run("権限のある表を読める", func(t *testing.T) {
			t.Parallel()

			testkit.NewTestTransactionRunner(t).WithinTx(func(ctx context.Context) {
				require.NoError(t, testkit.SetLocal(ctx, db, testkit.LocalSetting{Name: "role", Value: appRole}))

				q := query.Use(driver.Gorm(ctx, db))
				_, err := q.Outbox.WithContext(driver.WithQueryName(ctx, "rdb.test_count_outbox")).Count()

				require.NoError(t, err)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("表を空にできない", func(t *testing.T) {
			t.Parallel()

			requireDenied(t, db, func(ctx context.Context) error {
				return testkit.TruncateCascade(ctx, db, "outbox")
			})
		})
		t.Run("表を作れない", func(t *testing.T) {
			t.Parallel()

			requireDenied(t, db, func(ctx context.Context) error {
				return driver.Gorm(driver.WithQueryName(ctx, "rdb.test_create_probe"), db).Exec(createProbeSQL).Error
			})
		})
		t.Run("表の定義を変えられない", func(t *testing.T) {
			t.Parallel()

			requireDenied(t, db, func(ctx context.Context) error {
				return driver.Gorm(driver.WithQueryName(ctx, "rdb.test_alter_outbox"), db).Exec(alterOutboxSQL).Error
			})
		})
		t.Run("表を消せない", func(t *testing.T) {
			t.Parallel()

			requireDenied(t, db, func(ctx context.Context) error {
				return driver.Gorm(driver.WithQueryName(ctx, "rdb.test_drop_outbox"), db).Exec(dropOutboxSQL).Error
			})
		})
		t.Run("Migration の履歴を読めない", func(t *testing.T) {
			t.Parallel()

			requireDenied(t, db, func(ctx context.Context) error {
				var version int64

				return driver.Gorm(driver.WithQueryName(ctx, "rdb.test_read_migration_history"), db).Raw(readMigrationHistorySQL).Scan(&version).Error
			})
		})
	})
}
