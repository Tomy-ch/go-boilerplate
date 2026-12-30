package weekly

import (
	"cmp"
	"slices"

	"go-boilerplate/scripts/agent/closed-loop/issue"
	"go-boilerplate/scripts/agent/closed-loop/report"
	"go-boilerplate/scripts/agent/closed-loop/window"
)

// Unclassified は、分類の無い Issue をまとめるクラスタの名前です。
const Unclassified = "unclassified"

const (
	weightFrequency         = 1
	weightImpact            = 2
	weightHumanIntervention = 3
	weightRecurrence        = 4
)

const markPROpened = "prOpenedAt"

// Report は、週次の集計です。
type Report struct {
	Period report.Period `json:"period"`
	Issues int           `json:"issues"`
	// Unparsed は、期間に作られ、観測を読めなかった件数です。
	Unparsed               int       `json:"unparsed"`
	Clusters               []Cluster `json:"clusters"`
	PullRequestsUnreadable bool      `json:"pullRequestsUnreadable"`
	// WaitDominated は、merge 待ちが PR を開くまでの作業の時間を上回る窓の Issue 番号です。どちらかの時間が
	// 分からない窓は入りません。PR の時刻を読めなければ nil です。
	WaitDominated []int          `json:"waitDominated"`
	Closures      Closures       `json:"closures"`
	Reevaluations []Reevaluation `json:"reevaluations"`
	Workers       *WorkerTotals  `json:"workerObservations,omitempty"`
	Windows       []Window       `json:"-"`
	// PullRequestsError は、PR の時刻を読めなかった理由です。
	PullRequestsError error `json:"-"`
}

// WorkerTotals は、worker の窓数、計測のある窓数、呼び出し・失敗・中断の合計です。
type WorkerTotals struct {
	Windows    int `json:"windows"`
	Measured   int `json:"measured"`
	ToolCalls  int `json:"toolCalls"`
	Failures   int `json:"failures"`
	Interrupts int `json:"interrupts"`
}

// Cluster は、同じ分類の Issue をまとめた検討課題です。
type Cluster struct {
	Key       string `json:"key"`
	Issues    []int  `json:"issues"`
	Frequency int    `json:"frequency"`
	// Impact は、ツールの失敗の合計です。
	Impact int `json:"impact"`
	// HumanIntervention は、中断の合計です。
	HumanIntervention int `json:"humanIntervention"`
	// Recurrence は、IsRecurring を 0 か 1 で表します。
	Recurrence int `json:"recurrence"`
	// IsRecurring は、分類のあるクラスタに、期間の Issue が 2 件以上あるかどうかです。
	IsRecurring bool `json:"isRecurring"`
	Score       int  `json:"score"`
}

// Window は、期間の Issue 1 件が伝える窓の実測です。
type Window struct {
	Number      int
	Branch      string
	PR          *int
	Interrupts  *int
	Improvement string
	// FailureRate は、ツールの失敗の割合です。呼び出しか失敗を観測できないか、呼び出しが 0 件なら nil です。
	FailureRate *float64
	// MergeWaitSec は、PR の作成から merge までの秒数です。分からなければ nil です。
	MergeWaitSec *int64
}

// feedback は、観測を読めた Feedback Issue です。
type feedback struct {
	closure

	number      int
	kinds       []issue.Kind
	observation issue.Observation
	createdAt   int64
	improvement string
	pull        *PullRequest
}

// CountWorkers は、Period 内に閉じた worker の観測を集計して Workers を置き換えます。
func (r *Report) CountWorkers(observations map[string]issue.Observation) {
	r.Workers = &WorkerTotals{}
	for _, observation := range observations {
		if observation.ClosedAt == nil || !r.Period.Contains(*observation.ClosedAt) {
			continue
		}
		r.Workers.Windows++
		if observation.ToolCalls != nil {
			r.Workers.Measured++
		}
		r.Workers.ToolCalls += orZero(observation.ToolCalls)
		r.Workers.Failures += orZero(observation.ToolFailures)
		r.Workers.Interrupts += orZero(observation.Interrupts)
	}
}

// Summarize は、期間の観測から検討課題を並べ、期間の終わりまでの閉じ方と測り直しを添えます。
// 閉じた理由の無い Issue があれば失敗します。pulls は、期間の観測に PR があるときだけ呼び、失敗しても集計は返します。
func Summarize(
	period report.Period, issues, integrations []Issue, pulls func() (map[int]PullRequest, error),
) (Report, error) {
	if err := requireReasons(slices.Concat(issues, integrations)); err != nil {
		return Report{}, err
	}

	r := Report{Period: period, Windows: []Window{}}
	observed, inPeriod, unparsedClosed := []feedback{}, []feedback{}, 0

	for _, item := range issues {
		if item.CreatedAt.Unix() > period.To {
			continue
		}

		parsed, ok := item.feedback()

		switch within := period.Contains(item.CreatedAt.Unix()); {
		case !ok && within:
			r.Unparsed++
		case ok && within:
			inPeriod = append(inPeriod, parsed)
		}

		if ok {
			observed = append(observed, parsed)
		} else if item.closure().by(period.To) {
			unparsedClosed++
		}
	}

	r.PullRequestsError = attachPulls(inPeriod, pulls)
	r.PullRequestsUnreadable = r.PullRequestsError != nil

	if !r.PullRequestsUnreadable {
		r.WaitDominated = waitDominated(inPeriod)
	}

	merged := make([]integration, 0, len(integrations))
	for _, item := range integrations {
		merged = append(merged, integration{
			closure: item.closure(), number: item.Number, sources: sourcesIn(item.Body), kinds: item.kinds(),
		})
	}

	r.Issues = len(inPeriod)
	r.Clusters = clusterByKind(inPeriod)
	r.Closures = summarizeClosures(observed, merged, period.To)
	r.Closures.Unparsed = unparsedClosed
	r.Reevaluations = reevaluate(observed, merged, period.To)

	for _, item := range inPeriod {
		r.Windows = append(r.Windows, item.window())
	}

	return r, nil
}

// feedback は、本文の観測を読みます。読めなければ偽です。
func (i Issue) feedback() (feedback, bool) {
	observation := issue.ParseObservation(i.Body)
	if observation == nil {
		return feedback{}, false
	}

	return feedback{
		closure: i.closure(), number: i.Number, kinds: i.kinds(), observation: *observation,
		createdAt: i.CreatedAt.Unix(), improvement: issue.ParseSections(i.Body)[issue.Improvement],
	}, true
}

// attachPulls は、観測に PR の時刻を付けます。pulls を呼ぶ条件は Summarize の契約です。
func attachPulls(items []feedback, pulls func() (map[int]PullRequest, error)) error {
	if !slices.ContainsFunc(items, func(item feedback) bool { return item.observation.PR != nil }) {
		return nil
	}

	byNumber, err := pulls()
	if err != nil {
		return err
	}

	for i, item := range items {
		if item.observation.PR == nil {
			continue
		}

		if pull, ok := byNumber[*item.observation.PR]; ok {
			items[i].pull = &pull
		}
	}

	return nil
}

func clusterKeys(kinds []issue.Kind) []string {
	if len(kinds) == 0 {
		return []string{Unclassified}
	}

	keys := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		keys = append(keys, string(kind))
	}

	return keys
}

// clusterByKind は、分類ごとにまとめ、スコアの高い順に並べます。分類が複数ある Issue は、そのすべてで数えます。
func clusterByKind(items []feedback) []Cluster {
	groups := map[string]Cluster{}

	for _, item := range items {
		for _, key := range clusterKeys(item.kinds) {
			c := groups[key]
			c.Key = key
			c.Issues = append(c.Issues, item.number)
			c.Frequency++
			c.Impact += orZero(item.observation.ToolFailures)
			c.HumanIntervention += orZero(item.observation.Interrupts)
			groups[key] = c
		}
	}

	clusters := make([]Cluster, 0, len(groups))

	for _, c := range groups {
		if c.Key != Unclassified && c.Frequency > 1 {
			c.IsRecurring, c.Recurrence = true, 1
		}

		c.Score = c.Frequency*weightFrequency + c.Impact*weightImpact +
			c.HumanIntervention*weightHumanIntervention + c.Recurrence*weightRecurrence

		slices.Sort(c.Issues)
		clusters = append(clusters, c)
	}

	slices.SortFunc(clusters, func(a, b Cluster) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(a.Key, b.Key))
	})

	return clusters
}

func waitDominated(items []feedback) []int {
	numbers := []int{}

	for _, item := range items {
		wait := item.mergeWait()

		if work, ok := workBeforePR(item.observation.Phases); ok && wait != nil && *wait > work {
			numbers = append(numbers, item.number)
		}
	}

	slices.Sort(numbers)

	return numbers
}

func workBeforePR(phases []issue.Phase) (int64, bool) {
	sum, found := int64(0), false
	opened := slices.Index(window.MarkOrder, markPROpened)

	for _, phase := range phases {
		from, to := slices.Index(window.MarkOrder, phase.From), slices.Index(window.MarkOrder, phase.To)
		if from >= 0 && from < to && to <= opened {
			if phase.Sec < 0 {
				return 0, false
			}

			sum, found = sum+int64(phase.Sec), true
		}
	}

	return sum, found
}

func failureRate(o issue.Observation) *float64 {
	if o.ToolCalls == nil || o.ToolFailures == nil || *o.ToolCalls == 0 {
		return nil
	}

	return new(float64(*o.ToolFailures) / float64(*o.ToolCalls))
}

func (f feedback) mergeWait() *int64 {
	if f.pull == nil || f.pull.MergedAt == nil || *f.pull.MergedAt < f.pull.CreatedAt {
		return nil
	}

	return new(*f.pull.MergedAt - f.pull.CreatedAt)
}

func (f feedback) window() Window {
	return Window{
		Number: f.number, Branch: f.observation.Branch, PR: f.observation.PR, Interrupts: f.observation.Interrupts,
		Improvement: f.improvement, FailureRate: failureRate(f.observation), MergeWaitSec: f.mergeWait(),
	}
}

func orZero(n *int) int {
	if n == nil {
		return 0
	}

	return *n
}
