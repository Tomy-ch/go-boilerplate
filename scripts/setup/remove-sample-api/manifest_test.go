package main

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go-boilerplate/scripts/setup/lib/files"
	"go-boilerplate/scripts/setup/lib/markers"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func hasResidue(line string) bool {
	return slices.ContainsFunc(residueWords(), func(word string) bool {
		return strings.Contains(strings.ToLower(line), strings.ToLower(word))
	})
}

func Test_sampleDomains(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("すべてのドメインが、名前と説明とパスを持つ", func(t *testing.T) {
			t.Parallel()

			for _, domain := range sampleDomains {
				assert.NotEmpty(t, domain.name)
				assert.NotEmpty(t, domain.description, domain.name)
				assert.NotEmpty(t, domain.paths, domain.name)
			}
		})

		t.Run("Go のソースを消すドメインが、残留を探す語を持つ", func(t *testing.T) {
			t.Parallel()

			for _, domain := range sampleDomains {
				removesSource := slices.ContainsFunc(domain.paths, func(rel string) bool {
					return strings.HasPrefix(rel, "internal/") || strings.HasPrefix(rel, "cmd/")
				})

				assert.Equal(t, removesSource, len(domain.residues) > 0, domain.name)
			}
		})

		t.Run("撤去の後に残り得る行の例に、残留を探す語が当たる", func(t *testing.T) {
			t.Parallel()

			for _, line := range []string{
				`"example/internal/usecase/cart"`,
				`"example/internal/controller/job/cartgc"`,
				`"example/internal/domain/campaign"`,
				`"example/internal/controller/handler/v1/users/me/coupons"`,
				`"example/internal/usecase/purchase"`,
				`"example/internal/usecase/product/status"`,
				`"example/internal/infrastructure/rdb/query_service/product"`,
				`"example/internal/infrastructure/rdb/command_service/product"`,
				`"example/internal/infrastructure/webapi/address"`,
				`"example/internal/usecase/boundary/exchangerate"`,
				`"example/internal/controller/job/userpurge"`,
				`table: "user_roles"`,
				`CampaignUsecase campaign.Usecase`,
				`provide(NewCouponRepository)`,
				`cfg, err := newQueueConfig(outbox)`,
			} {
				assert.True(t, hasResidue(line), line)
			}
		})

		t.Run("登録したパスが、すべて実在する", func(t *testing.T) {
			t.Parallel()

			root := repository(t)

			for _, rel := range registeredPaths() {
				_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
				assert.NoError(t, err, rel)
			}
		})

		t.Run("消す workflow の、検査の宣言が在る", func(t *testing.T) {
			t.Parallel()

			declarations := read(t, repository(t), ".github/settings/checks.json")
			workflows := slices.DeleteFunc(registeredPaths(), func(rel string) bool { return path.Dir(rel) != ".github/workflows" })
			require.NotEmpty(t, workflows)

			for _, rel := range workflows {
				assert.Contains(t, declarations, `"workflow": "`+path.Base(rel)+`"`)
			}
		})

		t.Run("この道具と、撤去を検証する CI を登録している", func(t *testing.T) {
			t.Parallel()

			root := repository(t)
			paths := registeredPaths()

			require.Contains(t, paths, "scripts/setup/remove-sample-api")
			require.Contains(t, paths, ".github/workflows/sample-removal-check.yaml")
			assert.FileExists(t, filepath.Join(root, "scripts/setup/remove-sample-api/main.go"))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("残留を探す語が、汎用のコードの行に当たらない", func(t *testing.T) {
			t.Parallel()

			for _, line := range []string{
				`// production code のアドレス（address）`,
				`ORDER BY created_at`,
				`product := a * b`,
				`UserID uuid.UUID`,
				`ConsumerQueueConfig{env: cfg.ConsumerQueue}`,
				`"example/internal/usecase/tools/money"`,
				`token.NewFileSet()`,
			} {
				assert.False(t, hasResidue(line), line)
			}
		})

		t.Run("撤去の後に残る Go のソースに、残留を探す語が無い", func(t *testing.T) {
			t.Parallel()

			root := repository(t)
			sources, err := files.List(root, func(rel string) bool {
				return rel != "." && rel != "internal" && rel != "cmd" && !strings.HasPrefix(rel, "internal/") && !strings.HasPrefix(rel, "cmd/")
			}, func(rel string) bool {
				return strings.HasSuffix(rel, ".go") && !strings.HasSuffix(rel, "_test.go") && !strings.HasSuffix(rel, ".gen.go") && isScanTarget(rel)
			})
			require.NoError(t, err)
			require.NotEmpty(t, sources)

			for _, rel := range sources {
				kept, err := markers.Strip(read(t, root, rel), marker)
				require.NoError(t, err, rel)

				for line := range strings.Lines(kept.Content) {
					assert.False(t, hasResidue(line), "%s: %s", rel, line)
				}
			}
		})

		t.Run("ルートの外とルート自身を指すパスを持たない", func(t *testing.T) {
			t.Parallel()

			for _, rel := range registeredPaths() {
				assert.True(t, filepath.IsLocal(filepath.FromSlash(rel)), rel)
				assert.Equal(t, path.Clean(rel), rel)
				assert.NotEqual(t, ".", rel)
			}
		})

		t.Run("最上位のディレクトリを、丸ごと登録していない", func(t *testing.T) {
			t.Parallel()

			for _, rel := range registeredPaths() {
				assert.Contains(t, rel, "/")
			}
		})

		t.Run("同じパスを二重に登録していない", func(t *testing.T) {
			t.Parallel()

			paths := registeredPaths()

			assert.Len(t, slices.Compact(slices.Sorted(slices.Values(paths))), len(paths))
		})
	})
}

func Test_markerLiteralFiles(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("挙げたファイルが、すべて印の形を持つ", func(t *testing.T) {
			t.Parallel()

			root := repository(t)

			for _, rel := range markerLiteralFiles {
				assert.Regexp(t, `(?://|#|<!--)\s*`+marker+`:`, read(t, root, rel), rel)
			}
		})

		t.Run("走査するすべてのファイルで、印を落とせる", func(t *testing.T) {
			t.Parallel()

			_, err := stripFiles(repository(t), true)

			require.NoError(t, err)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("同じファイルを二重に宣言していない", func(t *testing.T) {
			t.Parallel()

			assert.Len(t, slices.Compact(slices.Sorted(slices.Values(markerLiteralFiles))), len(markerLiteralFiles))
		})

		t.Run("丸ごと消すパスと重ならない", func(t *testing.T) {
			t.Parallel()

			for _, literal := range markerLiteralFiles {
				assert.False(t, slices.ContainsFunc(registeredPaths(), func(rel string) bool {
					return literal == rel || strings.HasPrefix(literal, rel+"/")
				}), literal)
			}
		})
	})
}
