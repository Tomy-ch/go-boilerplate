package job

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseBatchSize(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("フラグ無しは0(usecase既定値)を返す", func(t *testing.T) {
			t.Parallel()

			got, err := ParseBatchSize(nil)
			require.NoError(t, err)
			assert.Equal(t, int32(0), got)
		})

		t.Run("--batch-size=N を解釈する", func(t *testing.T) {
			t.Parallel()

			got, err := ParseBatchSize([]string{"--batch-size=500"})
			require.NoError(t, err)
			assert.Equal(t, int32(500), got)
		})

		t.Run("最小値の1を受け付ける", func(t *testing.T) {
			t.Parallel()

			got, err := ParseBatchSize([]string{"--batch-size=1"})
			require.NoError(t, err)
			assert.Equal(t, int32(1), got)
		})

		t.Run("int32の上限を受け付ける", func(t *testing.T) {
			t.Parallel()

			got, err := ParseBatchSize([]string{"--batch-size=2147483647"})
			require.NoError(t, err)
			assert.Equal(t, int32(2147483647), got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("未知のフラグはエラー", func(t *testing.T) {
			t.Parallel()

			got, err := ParseBatchSize([]string{"--unknown"})
			require.ErrorIs(t, err, errUnknownFlag)
			require.EqualError(t, err, "--unknown: unknown flag")
			assert.Zero(t, got)
		})

		t.Run("正しい値の後に未知のフラグがあれば値を返さずエラー", func(t *testing.T) {
			t.Parallel()

			got, err := ParseBatchSize([]string{"--batch-size=500", "--unknown"})
			require.ErrorIs(t, err, errUnknownFlag)
			require.EqualError(t, err, "--unknown: unknown flag")
			assert.Zero(t, got)
		})

		t.Run("重複指定はフラグ名を示すエラー", func(t *testing.T) {
			t.Parallel()

			got, err := ParseBatchSize([]string{"--batch-size=1", "--batch-size=2"})
			require.ErrorIs(t, err, errDuplicateFlag)
			require.EqualError(t, err, "--batch-size=: duplicate flag")
			assert.Zero(t, got)
		})

		t.Run("0はエラー", func(t *testing.T) {
			t.Parallel()

			got, err := ParseBatchSize([]string{"--batch-size=0"})
			require.ErrorIs(t, err, errInvalidBatchSize)
			require.EqualError(t, err, "--batch-size=0: invalid batch size")
			assert.Zero(t, got)
		})

		t.Run("負数はエラー", func(t *testing.T) {
			t.Parallel()

			got, err := ParseBatchSize([]string{"--batch-size=-1"})
			require.ErrorIs(t, err, errInvalidBatchSize)
			require.EqualError(t, err, "--batch-size=-1: invalid batch size")
			assert.Zero(t, got)
		})

		t.Run("非数値はエラー", func(t *testing.T) {
			t.Parallel()

			got, err := ParseBatchSize([]string{"--batch-size=abc"})
			require.ErrorIs(t, err, errInvalidBatchSize)
			require.EqualError(t, err, "--batch-size=abc: invalid batch size")
			assert.Zero(t, got)
		})

		t.Run("int32の上限を超える値はエラー", func(t *testing.T) {
			t.Parallel()

			got, err := ParseBatchSize([]string{"--batch-size=2147483648"})
			require.ErrorIs(t, err, errInvalidBatchSize)
			require.EqualError(t, err, "--batch-size=2147483648: invalid batch size")
			assert.Zero(t, got)
		})
	})
}
