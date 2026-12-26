package main

import "github.com/spf13/cobra"

func registerCommands(rootCmd *cobra.Command) {
	rootCmd.AddCommand(
		newServeCommand(),
		newMigrateUpCommand(),
		newMigrateDownCommand(),
		newDBSeedCommand(),
		newFixCollationCommand(),
		newDumpSchemaCommand(),
		newMergeDMLCommand(),
		newJobCommand(runJobCommand),
		newWorkerCommand(runWorkerCommand),
		newOutboxRelayCommand(),
		newDBSlotCommand(),
		newRealtimeInitCommand(),
	)
}
