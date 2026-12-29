package rdb_test

import (
	"cmp"
	"context"
	"maps"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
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

	readRoleSQL = `SELECT oid, rolcanlogin OR rolsuper OR rolcreatedb OR rolcreaterole OR rolreplication OR rolbypassrls AS privileged,
		EXISTS (SELECT FROM pg_auth_members m WHERE m.member = r.oid) AS inherits
		FROM pg_roles r WHERE rolname = $1`
)

var errNotDenied = xerrors.New("拒否されるはずの操作が通りました")

type appRoleRow struct {
	OID        uint32 `gorm:"column:oid"`
	Privileged bool
	Inherits   bool
}

// appGrants は、public の表と、アプリが使う操作です。
var appGrants = map[string]string{
	"schema_migrations": "",

	"idempotency_keys":          readWrite,
	"outbox":                    readWrite,
	"realtime_stream_sequences": readInsertUpdate,

	// sample-api:begin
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
	// sample-api:end
}

func readGrants(ctx context.Context, t *testing.T, db driver.DatabaseDriver) map[string]string {
	t.Helper()

	var rows []struct {
		Relation   string
		Privileges string
	}
	require.NoError(t, driver.Gorm(ctx, db).Raw(listGrantsSQL, appRole).Scan(&rows).Error)

	grants := make(map[string]string, len(rows))
	for _, row := range rows {
		grants[row.Relation] = row.Privileges
	}

	return grants
}

func readAppRole(ctx context.Context, t *testing.T, db driver.DatabaseDriver) appRoleRow {
	t.Helper()

	var role appRoleRow
	require.NoError(t, driver.Gorm(ctx, db).Raw(readRoleSQL, appRole).Take(&role).Error)
	require.NotZero(t, role.OID)

	return role
}

// replaceNamed は、grants のうち sql に名前が出る表の操作だけを、privileges の値に替えて返します。
func replaceNamed(grants map[string]string, sql string, privileges map[string]string) map[string]string {
	replaced := maps.Clone(grants)
	for table := range grants {
		if regexp.MustCompile(`\b` + table + `\b`).MatchString(sql) {
			replaced[table] = privileges[table]
		}
	}

	return replaced
}

func grantMigrations(t *testing.T, direction string) []string {
	t.Helper()

	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	pattern := filepath.Join(filepath.Dir(file), "..", "..", "..", "database", "migrations", "*_grant_"+appRole+"_*."+direction+".sql")
	files, err := filepath.Glob(pattern)
	require.NoError(t, err)
	require.NotEmpty(t, files)

	statements := make([]string, 0, len(files))
	for _, name := range files {
		body, err := pkgfs.OS{}.ReadFile(name)
		require.NoError(t, err)
		statements = append(statements, string(body))
	}

	return statements
}

func TestAppRoleGrants(t *testing.T) {
	t.Parallel()

	db := testkit.NewTestDB(t)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("public のすべての表で、宣言した操作だけが付いている", func(t *testing.T) {
			t.Parallel()

			testkit.NewTestTransactionRunner(t).WithinTx(func(ctx context.Context) {
				assert.Equal(t, appGrants, readGrants(ctx, t, db),
					"表を足したら、Migration で "+appRole+" に要る操作を GRANT し、appGrants に同じ操作を書くこと。")
			})
		})

		t.Run("権限の Migration は、1 つずつ戻しても進めても、書いた表の権限だけを変え、役割を残す", func(t *testing.T) {
			t.Parallel()

			downs := grantMigrations(t, "down")
			slices.Reverse(downs)
			ups := grantMigrations(t, "up")

			testkit.NewTestTransactionRunner(t).WithinTx(func(ctx context.Context) {
				role := readAppRole(ctx, t, db)
				want := appGrants
				step := func(sql string, privileges map[string]string) {
					next := replaceNamed(want, sql, privileges)
					require.NotEqual(t, want, next, sql)
					require.NoError(t, driver.Gorm(ctx, db).Exec(sql).Error)
					require.Equal(t, next, readGrants(ctx, t, db), sql)
					require.Equal(t, role, readAppRole(ctx, t, db), sql)
					want = next
				}

				for _, down := range downs {
					step(down, nil)
				}
				for _, up := range ups {
					step(up, appGrants)
				}
				assert.Equal(t, appGrants, want)
			})
		})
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

				_, err := query.Use(driver.Gorm(ctx, db)).Outbox.WithContext(ctx).Count()

				require.NoError(t, err)
			})
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		exec := func(sql string) func(context.Context) error {
			return func(ctx context.Context) error { return driver.Gorm(ctx, db).Exec(sql).Error }
		}
		denied := func(run func(context.Context) error) func(*testing.T) {
			return func(t *testing.T) {
				t.Parallel()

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
		}

		t.Run("表を空にできない", denied(func(ctx context.Context) error {
			return testkit.TruncateCascade(ctx, db, "outbox")
		}))
		t.Run("表を作れない", denied(exec("CREATE TABLE role_grants_probe (id INT)")))
		t.Run("表の定義を変えられない", denied(exec("ALTER TABLE outbox ADD COLUMN role_grants_probe INT")))
		t.Run("表を消せない", denied(exec("DROP TABLE outbox")))
		t.Run("Migration の履歴を読めない", denied(exec("SELECT version FROM schema_migrations")))
	})
}
