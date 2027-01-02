package daoexpr

import (
	"testing"

	"go-boilerplate/internal/infrastructure/rdb/daoexpr/internal/sample"

	"github.com/stretchr/testify/assert"
)

func TestRelationPath(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("関連を渡した順にたどる", func(t *testing.T) {
			t.Parallel()
			got := sample.Path(RelationPath(sample.Parent, sample.Children, sample.Parent))
			assert.Equal(t, "Parent.Children.Parent", got)
		})
	})
}
