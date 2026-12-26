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

		t.Run("7つの分類をすべて読み取る", func(t *testing.T) {
			t.Parallel()

			assert.Equal(t,
				[]Kind{"skill", "architecture", "documentation", "tooling", "ai-misread", "ci", "developer-experience"},
				KindsOf([]string{
					"feedback/skill", "feedback/architecture", "feedback/documentation", "feedback/tooling",
					"feedback/ai-misread", "feedback/ci", "feedback/developer-experience",
				}))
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
