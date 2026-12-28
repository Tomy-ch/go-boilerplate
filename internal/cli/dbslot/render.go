package dbslot

import (
	"context"
	"fmt"
	"strings"
)

// PrintEnv は、make のレシピが eval して読む KEY=VALUE を出力します。
func (r *Resolver) PrintEnv(ctx context.Context) error {
	values, err := r.Resolve(ctx)
	if err != nil {
		return err
	}

	_, _ = fmt.Fprint(r.out, RenderEnv(values))

	return nil
}

// PrintValues は、解決済みの値を人間向けに表示します。どの compose プロジェクトとどの
// データベースを叩くのかは、この経路が唯一の確認窓口になります。
func (r *Resolver) PrintValues(ctx context.Context) error {
	values, err := r.Resolve(ctx)
	if err != nil {
		return err
	}

	_, _ = fmt.Fprint(r.out, RenderValues(values))

	return nil
}

// RenderEnv は、解決済みの値を make のレシピが eval できる KEY=VALUE へ整形します。
func RenderEnv(v Values) string {
	pairs := [][2]string{
		{"GOBP_GIT_CONTEXT", v.Git.String()},
		{"DB_LOCAL", v.DBLocal},
		{"DB_TEST", v.DBTest},
		{"SCHEMA_GEN_DB", v.SchemaGenDB},
		{"APP_PROJECT", v.AppProject},
		{"AUTH_ISSUER", v.AuthIssuer},
		{"INFRA_NO_RECREATE", v.InfraNoRecreate},
		{"REALTIME_TABLE_SUFFIX", v.RealtimeTableSuffix},
		{"REALTIME_QUEUE_PREFIX", v.RealtimeQueuePrefix},
		{"REALTIME_TOPIC", v.RealtimeTopic},
	}

	var sb strings.Builder
	for _, kv := range pairs {
		fmt.Fprintf(&sb, "%s='%s'\n", kv[0], strings.ReplaceAll(kv[1], "'", `'\''`))
	}

	return sb.String()
}

// RenderValues は、解決済みの値を人間向けの一覧へ整形します。
func RenderValues(v Values) string {
	var sb strings.Builder

	sb.WriteString("\n--- この checkout の解決済みの値 ---\n")
	fmt.Fprintf(&sb, "git context       : %s\n", v.Git)
	fmt.Fprintf(&sb, "slot held         : %s\n", yesNo(v.SlotHeld))
	fmt.Fprintf(&sb, "DB_LOCAL          : %s\n", orDefault(v.DBLocal, "（なし）"))
	fmt.Fprintf(&sb, "DB_TEST           : %s\n", orDefault(v.DBTest, "（なし）"))
	fmt.Fprintf(&sb, "SCHEMA_GEN_DB     : %s\n", orDefault(v.SchemaGenDB, "（なし）"))
	fmt.Fprintf(&sb, "APP_PROJECT       : %s\n", orDefault(v.AppProject, "（なし）"))
	fmt.Fprintf(&sb, "AUTH_ISSUER       : %s\n", v.AuthIssuer)
	fmt.Fprintf(&sb, "INFRA_NO_RECREATE : %s\n", orDefault(v.InfraNoRecreate, "（起動のときに、ほかの checkout が使用中かを見て決めます）"))
	fmt.Fprintf(&sb, "REALTIME_TABLE    : %s\n", orDefault(v.RealtimeTableSuffix, "（なし）"))
	fmt.Fprintf(&sb, "REALTIME_QUEUE    : %s\n", orDefault(v.RealtimeQueuePrefix, "（なし）"))
	fmt.Fprintf(&sb, "REALTIME_TOPIC    : %s\n", orDefault(v.RealtimeTopic, "（なし）"))

	return sb.String()
}

// orDefault は、value が空なら def を返します。
func orDefault(value, def string) string {
	if value == "" {
		return def
	}

	return value
}

// yesNo は、真偽を表示用の文字列にします。
func yesNo(v bool) string {
	if v {
		return "yes"
	}

	return "no"
}
