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

		tests := map[string]struct {
			args []string
			want int32
		}{
			"フラグ無しは0(usecase既定値)を返す": {args: nil, want: 0},
			"--batch-size=N を解釈する":   {args: []string{"--batch-size=500"}, want: 500},
			"int32の上限を受け付ける":         {args: []string{"--batch-size=2147483647"}, want: 2147483647},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				got, err := ParseBatchSize(tt.args)
				require.NoError(t, err)
				assert.Equal(t, tt.want, got)
			})
		}
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		tests := map[string]struct {
			args    []string
			wantErr error
			wantMsg string
		}{
			"未知のフラグはエラー": {
				args:    []string{"--unknown"},
				wantErr: errUnknownFlag,
				wantMsg: "--unknown: unknown flag",
			},
			"重複指定はフラグ名を示すエラー": {
				args:    []string{"--batch-size=1", "--batch-size=2"},
				wantErr: errDuplicateFlag,
				wantMsg: "--batch-size=: duplicate flag",
			},
			"0はエラー": {
				args:    []string{"--batch-size=0"},
				wantErr: errInvalidBatchSize,
				wantMsg: "--batch-size=0: invalid batch size",
			},
			"負数はエラー": {
				args:    []string{"--batch-size=-1"},
				wantErr: errInvalidBatchSize,
				wantMsg: "--batch-size=-1: invalid batch size",
			},
			"非数値はエラー": {
				args:    []string{"--batch-size=abc"},
				wantErr: errInvalidBatchSize,
				wantMsg: "--batch-size=abc: invalid batch size",
			},
			"int32の上限を超える値はエラー": {
				args:    []string{"--batch-size=2147483648"},
				wantErr: errInvalidBatchSize,
				wantMsg: "--batch-size=2147483648: invalid batch size",
			},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				got, err := ParseBatchSize(tt.args)
				require.ErrorIs(t, err, tt.wantErr)
				require.EqualError(t, err, tt.wantMsg)
				assert.Zero(t, got)
			})
		}
	})
}
