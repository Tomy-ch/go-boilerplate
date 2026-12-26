def nonempty_text: type == "string" and test("\\S");

def dispatched: .outcome == "completed" or .outcome == "failed";

def valid_record:
  type == "object"
  and (.run | nonempty_text)
  and (.mode | IN("full", "draft-review", "single"))
  and (.stage | IN("3a", "3b", "3c"))
  and (.outcome | IN("completed", "failed", "omitted", "unavailable"))
  and (if dispatched then
    (.attempt | type == "number" and . > 0 and floor == .)
    and ([.requested_model, .requested_effort, .actual_model, .actual_effort] | all(nonempty_text))
  else
    .attempt == 0 and (.reason | nonempty_text)
    and (has("requested_model") or has("requested_effort") or has("actual_model") or has("actual_effort") | not)
  end);

def counts: group_by(.) | map({key: .[0], value: length}) | from_entries;

def summarize_attempts:
  map(select(dispatched))
  | {
      dispatch_attempts: length,
      requested_models: (map(.requested_model) | counts),
      requested_efforts: (map(.requested_effort) | counts),
      actual_models: (map(.actual_model) | counts),
      actual_efforts: (map(.actual_effort) | counts)
    };

def summarize_stage($mode_records; $stage; $run_count):
  [$mode_records[] | select(.stage == $stage)] as $records
  | {
      stage: $stage,
      missing_runs: ($run_count - ($records | [.[].run] | unique | length)),
      outcomes: ($records | map(.outcome) | counts)
    } + ($records | summarize_attempts);

def consecutive_attempts:
  ([.[] | select(dispatched) | .attempt] | sort) as $attempts
  | $attempts == [range(1; ($attempts | length) + 1)];

if length == 0 then error("計画段の記録がありません")
elif any(.[]; valid_record | not) then error("計画段の記録形式が不正です")
elif any(group_by([.run, .stage, .attempt])[]; length > 1) then error("同じ計画段の試行が重複しています")
elif any(group_by(.run)[]; [.[].mode] | unique | length != 1) then error("同じ作業の計画モードが一致しません")
elif any(group_by([.run, .stage])[]; consecutive_attempts | not) then error("計画段の試行番号が連続していません")
else
  {
    observed_runs: ([.[].run] | unique | length),
    modes: (group_by(.mode) | map(. as $records
      | ([.[].run] | unique | length) as $run_count
      | {
          mode: .[0].mode,
          observed_runs: $run_count,
          stages: (["3a", "3b", "3c"] | map(summarize_stage($records; .; $run_count)))
        } + ($records | summarize_attempts)))
  }
end
