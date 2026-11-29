package pinselection

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_Parse(t *testing.T) {
	t.Parallel()
	valid := func(value string) bool { return value == "pin" }

	t.Run("承認値と対象を保持する", func(t *testing.T) {
		t.Parallel()
		selection, err := Parse("a=pin", "a", "a=pin", valid)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"a": "pin"}, selection.Approved)
		assert.Equal(t, map[string]bool{"a": true}, selection.Only)
		assert.Equal(t, map[string]string{"a": "pin"}, selection.Expected)
	})
	for _, tc := range []struct {
		name        string
		allow, only string
		expect      string
		want        error
	}{
		{name: "早期採用値の形式不正", allow: "a=bad", want: ErrAllowFresh},
		{name: "早期採用値の重複", allow: "a=pin,a=pin", want: ErrAllowFresh},
		{name: "対象の重複", only: "a,a", want: ErrOnly},
		{name: "承認値の形式不正", expect: "a=bad", want: ErrOnly},
		{name: "承認値の重複", expect: "a=pin,a=pin", want: ErrOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := Parse(tc.allow, tc.only, tc.expect, valid)
			require.ErrorIs(t, err, tc.want)
		})
	}
}

func Test_New(t *testing.T) {
	t.Parallel()
	approved := map[string]string{"a": "pin"}
	only := map[string]bool{"a": true}
	selection := New(approved, only)
	assert.Nil(t, selection.Expected)
	selection = New(approved, only, map[string]string{"a": "pin"})
	assert.Equal(t, "pin", selection.Expected["a"])
}

func Test_parsePins(t *testing.T) {
	t.Parallel()
	valid := func(value string) bool { return value == "pin" }
	pins, err := parsePins("a=pin,b=pin", valid, ErrOnly)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"a": "pin", "b": "pin"}, pins)
	_, err = parsePins("a=bad", valid, ErrOnly)
	require.ErrorIs(t, err, ErrOnly)
}

func Test_ParseOnly(t *testing.T) {
	t.Parallel()
	only, err := ParseOnly("a,b")
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"a": true, "b": true}, only)
	_, err = ParseOnly("a,a")
	require.ErrorIs(t, err, ErrOnly)
}

func Test_Selection_Validate(t *testing.T) {
	t.Parallel()
	keys := map[string]bool{"a": true, "b": true}
	for _, tc := range []struct {
		name      string
		selection Selection
		want      error
	}{
		{name: "承認済み対象", selection: Selection{Only: map[string]bool{"a": true}, Expected: map[string]string{"a": "pin"}}},
		{name: "選択対象の承認値なし", selection: Selection{Only: map[string]bool{"a": true}}, want: ErrOnly},
		{name: "早期採用の対象外", selection: Selection{Approved: map[string]string{"c": "pin"}}, want: ErrAllowFresh},
		{
			name: "早期採用の選択外",
			selection: Selection{
				Approved: map[string]string{"b": "pin"},
				Only:     map[string]bool{"a": true},
				Expected: map[string]string{"a": "pin"},
			},
			want: ErrAllowFresh,
		},
		{name: "選択対象が存在しない", selection: Selection{Only: map[string]bool{"c": true}, Expected: map[string]string{"c": "pin"}}, want: ErrOnly},
		{name: "承認値の対象外", selection: Selection{Expected: map[string]string{"b": "pin"}}, want: ErrOnly},
		{
			name: "早期採用値と承認値の不一致",
			selection: Selection{
				Approved: map[string]string{"a": "old"},
				Only:     map[string]bool{"a": true},
				Expected: map[string]string{"a": "pin"},
			},
			want: ErrAllowFresh,
		},
		{name: "選択対象の承認値欠落", selection: Selection{Only: map[string]bool{"a": true}, Expected: map[string]string{}}, want: ErrOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tc.selection.Validate(keys)
			if tc.want == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, tc.want)
		})
	}
}

func Test_Selection_validateTargets(t *testing.T) {
	t.Parallel()
	selection := New(map[string]string{"a": "pin"}, map[string]bool{"a": true})
	require.NoError(t, selection.validateTargets(map[string]bool{"a": true}))
	require.ErrorIs(t, selection.validateTargets(map[string]bool{"b": true}), ErrAllowFresh)
}

func Test_Selection_validateExpected(t *testing.T) {
	t.Parallel()
	selection := New(map[string]string{"a": "pin"}, map[string]bool{"a": true}, map[string]string{"a": "pin"})
	require.NoError(t, selection.validateExpected())
	selection.Expected["a"] = "other"
	require.ErrorIs(t, selection.validateExpected(), ErrAllowFresh)
}

func Test_ValidateKeys(t *testing.T) {
	t.Parallel()
	selection := New(nil, map[string]bool{"a": true}, map[string]string{"a": "pin"})
	require.NoError(t, ValidateKeys(selection, map[string]int{"a": 1}))
	require.ErrorIs(t, ValidateKeys(selection, map[string]int{"b": 1}), ErrOnly)
}

func Test_Selection_RetainUnselected(t *testing.T) {
	t.Parallel()
	selection := Selection{Only: map[string]bool{"a": true}}
	lock := map[string]string{}
	retained, err := selection.RetainUnselected("b", map[string]string{"b": "old"}, lock)
	require.NoError(t, err)
	assert.True(t, retained)
	assert.Equal(t, "old", lock["b"])
	retained, err = selection.RetainUnselected("a", nil, lock)
	require.NoError(t, err)
	assert.False(t, retained)
	_, err = selection.RetainUnselected("b", nil, lock)
	require.ErrorIs(t, err, ErrOnly)
}

func Test_Selection_Candidate(t *testing.T) {
	t.Parallel()
	selection := Selection{Only: map[string]bool{"a": true}, Expected: map[string]string{"a": "pin"}}
	age, err := selection.Candidate("a", "pin", 14)
	require.NoError(t, err)
	assert.Equal(t, 14, age)
	_, err = selection.Candidate("a", "other", 14)
	require.ErrorIs(t, err, ErrOnly)
	selection.Approved = map[string]string{"a": "pin"}
	age, err = selection.Candidate("a", "pin", 14)
	require.NoError(t, err)
	assert.Zero(t, age)
	selection.Only = nil
	selection.Expected = nil
	_, err = selection.Candidate("a", "other", 14)
	require.ErrorIs(t, err, ErrAllowFresh)
}
