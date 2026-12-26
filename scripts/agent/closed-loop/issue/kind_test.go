package issue

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestKindsOf(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接頭辞を外して、ラベルの順に分類を取り出す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []Kind{KindSkill, KindCI}, KindsOf([]string{"feedback/skill", "feedback/ci"}))
		})

		t.Run("付けたラベルから、すべての分類を読み返せる", func(t *testing.T) {
			t.Parallel()

			labels := make([]string, 0, len(Kinds))
			for _, kind := range Kinds {
				labels = append(labels, kind.Label())
			}

			assert.Equal(t, Kinds, KindsOf(labels))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("接頭辞の無いラベルと知らない分類を捨てる", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []Kind{KindSkill}, KindsOf([]string{"feedback", "skill", "feedback/unknown", "feedback/skill"}))
		})

		t.Run("ラベルが無ければ空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, KindsOf(nil))
		})
	})
}

func TestKind_Label(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("分類のラベルの名前を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "feedback/ai-misread", KindAIMisread.Label())
		})
	})
}
