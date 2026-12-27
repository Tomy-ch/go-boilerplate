package main

import (
	"io"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func executeQuietly(cmd *cobra.Command, args ...string) error {
	cmd.SetArgs(args)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	return cmd.Execute()
}

func Test_newDBSlotRequireOwnerCommand(t *testing.T) {
	t.Parallel()

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("空の --db を、省略とみなさず断る", func(t *testing.T) {
			t.Parallel()

			require.ErrorContains(t, executeQuietly(newDBSlotRequireOwnerCommand(), "--db="), "the database name is empty")
		})

		t.Run("未知の役割を断る", func(t *testing.T) {
			t.Parallel()

			err := executeQuietly(newDBSlotRequireOwnerCommand(), "--db=x", "--role=prd")
			require.ErrorContains(t, err, "unknown database role")
		})

		t.Run("旗の付け忘れで余った引数を、無視せず断る", func(t *testing.T) {
			t.Parallel()

			require.ErrorContains(t, executeQuietly(newDBSlotRequireOwnerCommand(), "wt3_local"), "unknown command")
		})
	})
}
