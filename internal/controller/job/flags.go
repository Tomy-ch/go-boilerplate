package job

import (
	"strconv"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const batchSizeFlagPrefix = "--batch-size="

var (
	errUnknownFlag      = xerrors.New("unknown flag")
	errDuplicateFlag    = xerrors.New("duplicate flag")
	errInvalidBatchSize = xerrors.New("invalid batch size")
)

// ParseBatchSize は、--batch-size=N フラグを解釈します。未指定なら 0（usecase 側で既定値）。
func ParseBatchSize(args []string) (int32, error) {
	var batchSize int32
	seen := false
	for _, a := range args {
		if !strings.HasPrefix(a, batchSizeFlagPrefix) {
			return 0, xerrors.Wrap(errUnknownFlag, a)
		}
		if seen {
			return 0, xerrors.Wrap(errDuplicateFlag, batchSizeFlagPrefix)
		}
		seen = true

		n, err := strconv.ParseInt(strings.TrimPrefix(a, batchSizeFlagPrefix), 10, 32)
		if err != nil || n <= 0 {
			return 0, xerrors.Wrap(errInvalidBatchSize, a)
		}
		batchSize = int32(n)
	}
	return batchSize, nil
}
