package main

var allowances = []allowance{
	{
		file:     "internal/cli/fixcollation/README.md",
		contains: "while the template carries a stale collation version",
		reason:   "PostgreSQL の template データベース（`template1`）の話であり、リポジトリの頒布形態とは無関係。",
	},
}

type allowance struct {
	file     string
	contains string
	reason   string
}
