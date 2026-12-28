package product

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"go-boilerplate/internal/apperror"
	domainproduct "go-boilerplate/internal/domain/product"
	"go-boilerplate/internal/usecase/boundary/objectstorage"
	uuidtestkit "go-boilerplate/pkg/uuid/testkit"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// imageKeyAt は、issuedAt に採番された UUIDv7 を持つ商品画像のキーを返します。seq は同時刻のキーを区別します。
func imageKeyAt(t *testing.T, issuedAt time.Time, seq int) string {
	t.Helper()
	ms := issuedAt.UnixMilli()
	return fmt.Sprintf("products/%08x-%04x-7000-8000-%012x.png", ms>>16, ms&0xffff, seq)
}

// imageAt は、path を参照する商品画像を返します。
func imageAt(t *testing.T, path string, displaySort int) domainproduct.Image {
	t.Helper()
	return domainproduct.NewImage(uuidtestkit.NewTestFromSalt(t, path),
		domainproduct.ImageAttributes{ImagePath: path, DisplaySort: displaySort})
}

func Test_ensureImagesReferenceable(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 1, 12, 0, 0, 0, time.UTC)
	// 公開している期限。実装の定数が動いたことを検出するため、値を直接書く。
	oldest := now.Add(-23 * time.Hour)
	expired := oldest.Add(-time.Millisecond)

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("採番から23時間ちょうどのパスは参照できる", func(t *testing.T) {
			t.Parallel()

			err := ensureImagesReferenceable([]domainproduct.Image{imageAt(t, imageKeyAt(t, oldest, 1), 1)}, nil, now)

			require.NoError(t, err)
		})

		t.Run("商品が既に参照しているパスは、期限を過ぎていてもUUIDv7でなくても参照できる", func(t *testing.T) {
			t.Parallel()

			old := imageKeyAt(t, expired, 1)
			current := []domainproduct.Image{imageAt(t, old, 1), imageAt(t, "products/legacy.png", 2)}
			images := []domainproduct.Image{imageAt(t, "products/legacy.png", 1), imageAt(t, old, 2)}

			require.NoError(t, ensureImagesReferenceable(images, current, now))
		})

		t.Run("判定する側の時計より後に採番されたパスも参照できる", func(t *testing.T) {
			t.Parallel()

			ahead := imageAt(t, imageKeyAt(t, now.Add(time.Minute), 1), 1)

			require.NoError(t, ensureImagesReferenceable([]domainproduct.Image{ahead}, nil, now))
		})

		t.Run("画像が無ければ通る", func(t *testing.T) {
			t.Parallel()

			require.NoError(t, ensureImagesReferenceable(nil, nil, now))
		})

		t.Run("受け付けた最も古いパスは、1時間後までに始まる回収の候補にならない", func(t *testing.T) {
			t.Parallel()

			key := imageKeyAt(t, oldest, 1)
			require.NoError(t, ensureImagesReferenceable([]domainproduct.Image{imageAt(t, key, 1)}, nil, now))
			// 保存先の時計は、採番した側より遅れていてもよい。
			objects := []objectstorage.Object{{Key: key, ModifiedAt: oldest.Add(-48 * time.Hour)}}

			sweepStart := now.Add(time.Hour)

			assert.Empty(t, agedImageKeys(objects, sweepStart.Add(-DefaultImageGCGrace)))
			assert.Equal(t, []string{key}, agedImageKeys(objects, sweepStart.Add(time.Millisecond-DefaultImageGCGrace)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		assertRejected := func(t *testing.T, err error) {
			t.Helper()
			require.ErrorIs(t, err, apperror.ErrValidation)
			meta, ok := apperror.MetaFrom(err)
			require.True(t, ok)
			assert.Equal(t, []string{"images"}, meta.Details())
		}

		t.Run("採番から23時間を1ミリ秒でも過ぎたパスは拒否する", func(t *testing.T) {
			t.Parallel()

			assertRejected(t, ensureImagesReferenceable([]domainproduct.Image{imageAt(t, imageKeyAt(t, expired, 1), 1)}, nil, now))
		})

		t.Run("UUIDv7でないパスは拒否する", func(t *testing.T) {
			t.Parallel()

			img := imageAt(t, "products/b1d4e0f2-3c5a-4b6d-8e7f-1a2b3c4d5e6f.png", 1)

			assertRejected(t, ensureImagesReferenceable([]domainproduct.Image{img}, nil, now))
		})

		t.Run("現在のパスと拡張子だけが違う、期限を過ぎたパスは拒否する", func(t *testing.T) {
			t.Parallel()

			png := imageKeyAt(t, expired, 1)
			current := []domainproduct.Image{imageAt(t, png, 1)}
			webp := imageAt(t, strings.TrimSuffix(png, ".png")+".webp", 1)

			assertRejected(t, ensureImagesReferenceable([]domainproduct.Image{webp}, current, now))
		})

		t.Run("据え置くパスと期限を過ぎた新しいパスが混ざれば拒否する", func(t *testing.T) {
			t.Parallel()

			kept := imageAt(t, imageKeyAt(t, expired, 1), 1)
			added := imageAt(t, imageKeyAt(t, expired, 2), 2)

			assertRejected(t, ensureImagesReferenceable([]domainproduct.Image{kept, added}, []domainproduct.Image{kept}, now))
		})
	})
}

func Test_imageKeyTime(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("キーのUUIDv7が持つ時刻を返す", func(t *testing.T) {
			t.Parallel()

			actual, ok := imageKeyTime("products/017f22e2-79b0-7cc3-98c4-dc0c0c07398f.webp")

			require.True(t, ok)
			assert.Equal(t, time.Date(2022, time.February, 22, 19, 22, 22, 0, time.UTC), actual)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("UUIDでないキーは時刻を返さない", func(t *testing.T) {
			t.Parallel()

			_, ok := imageKeyTime("products/a.png")

			assert.False(t, ok)
		})

		t.Run("接頭辞の無いキーは時刻を返さない", func(t *testing.T) {
			t.Parallel()

			_, ok := imageKeyTime("017f22e2-79b0-7cc3-98c4-dc0c0c07398f.png")

			assert.False(t, ok)
		})

		t.Run("拡張子の無いキーは時刻を返さない", func(t *testing.T) {
			t.Parallel()

			_, ok := imageKeyTime("products/017f22e2-79b0-7cc3-98c4-dc0c0c07398f")

			assert.False(t, ok)
		})

		t.Run("アップロードが付けない拡張子のキーは時刻を返さない", func(t *testing.T) {
			t.Parallel()

			_, ok := imageKeyTime("products/017f22e2-79b0-7cc3-98c4-dc0c0c07398f.png.extra")

			assert.False(t, ok)
		})

		t.Run("小文字の36桁でないUUIDのキーは時刻を返さない", func(t *testing.T) {
			t.Parallel()

			_, ok := imageKeyTime("products/017F22E2-79B0-7CC3-98C4-DC0C0C07398F.png")

			assert.False(t, ok)
		})

		t.Run("UUIDv7でないキーは時刻を返さない", func(t *testing.T) {
			t.Parallel()

			_, ok := imageKeyTime("products/b1d4e0f2-3c5a-4b6d-8e7f-1a2b3c4d5e6f.png")

			assert.False(t, ok)
		})
	})
}
