package issue

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

// WorkerSinkLabel は、worker の計測コメントを受け付ける専用 Issue のラベルです。
const WorkerSinkLabel = "feedback-worker-observations"

const workerSinkMarker = "<!-- closed-loop-worker-sink:v1 -->"

// WorkerCommentPrefix は、worker の計測コメントの先頭行です。
const WorkerCommentPrefix = "<!-- closed-loop-worker-observation:v1 -->\n"

var errWorkerSink = xerrors.New("worker 観測の専用 Issue を一意に特定できません")

// WorkerSink は、専用 Issue の番号と、窓 ID ごとの観測を返します。対象が無ければ番号は 0 です。
func WorkerSink(gh func(...string) (string, error), slug string) (int, map[string]Observation, error) {
	base := "repos/" + slug + "/issues"
	output, err := gh("--slurp", base+"?state=open&labels="+WorkerSinkLabel+"&per_page=100")
	if err != nil {
		return 0, nil, err
	}

	number, err := workerSinkNumber(output)
	if err != nil || number == 0 {
		return 0, nil, err
	}

	output, err = gh("--slurp", base+"/"+strconv.Itoa(number)+"/comments?per_page=100")
	if err != nil {
		return 0, nil, err
	}

	observations, err := workerComments(output)

	return number, observations, err
}

func workerSinkNumber(output string) (int, error) {
	var pages [][]struct {
		Number      int             `json:"number"`
		Body        string          `json:"body"`
		PullRequest json.RawMessage `json:"pull_request"` //nolint:tagliatelle // GitHub の API の名前
	}
	if err := json.Unmarshal([]byte(output), &pages); err != nil {
		return 0, err
	}
	if pages == nil {
		return 0, errWorkerSink
	}

	number := 0
	for _, item := range slices.Concat(pages...) {
		if len(item.PullRequest) > 0 || !strings.HasPrefix(item.Body, workerSinkMarker+"\n") {
			continue
		}
		if number != 0 || item.Number <= 0 {
			return 0, errWorkerSink
		}
		number = item.Number
	}

	return number, nil
}

func workerComments(output string) (map[string]Observation, error) {
	var comments [][]struct {
		Body              string `json:"body"`
		AuthorAssociation string `json:"author_association"` //nolint:tagliatelle // GitHub の API の名前
	}
	if err := json.Unmarshal([]byte(output), &comments); err != nil {
		return nil, err
	}
	if comments == nil {
		return nil, errWorkerSink
	}

	result := map[string]Observation{}
	for _, comment := range slices.Concat(comments...) {
		switch comment.AuthorAssociation {
		case "OWNER", "MEMBER", "COLLABORATOR":
		default:
			continue
		}
		block, ok := strings.CutPrefix(comment.Body, WorkerCommentPrefix)
		if !ok {
			continue
		}
		observation := ParseObservation(block)
		if observation == nil || observation.Kind != "cluster-worker" ||
			observation.ClosedAt == nil || *observation.ClosedAt <= 0 || block != observation.Block() {
			continue
		}
		if _, seen := result[observation.WindowID]; !seen {
			result[observation.WindowID] = *observation
		}
	}

	return result, nil
}
