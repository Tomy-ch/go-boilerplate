package send

import (
	"slices"

	"go-boilerplate/pkg/xerrors"
	"go-boilerplate/scripts/agent/closed-loop/event"
	"go-boilerplate/scripts/agent/closed-loop/reading"
	"go-boilerplate/scripts/agent/closed-loop/window"
)

var (
	errMismatch      = xerrors.New("指定した窓とセッションが一致しません")
	errOpen          = xerrors.New("窓が閉じていません")
	errUnreadable    = xerrors.New("窓に読める記録がありません")
	errUnpublishable = xerrors.New("計測値に決めた形でない行があるため、要約しません")
	errNoSummary     = xerrors.New("要約がありません")
)

// Preview は、窓 windowID を model で要約します。送出はせず、状態も書きません。
func Preview(windows []window.Window, windowID, sessionID string, observer Observer, model Model) (*reading.Summary, error) {
	i := slices.IndexFunc(windows, func(w window.Window) bool { return w.ID == windowID })
	if i < 0 || !ownedBy(windows[i], sessionID) {
		return nil, errMismatch
	}

	if _, closed := windows[i].At(window.Closed); !closed {
		return nil, errOpen
	}

	target := observer.observe(windows[i])
	if target == nil {
		return nil, errUnreadable
	}

	if !reading.PublishableObservation(target.observation.Block()) {
		return nil, errUnpublishable
	}

	summary, state := reading.Summarize(target.observation, target.events, []event.Client{event.Claude, event.Codex}, model)
	if summary == nil {
		return nil, xerrors.Wrap(errNoSummary, string(state))
	}

	return summary, nil
}

// ownedBy は、窓がセッション sessionID だけのものかどうかを返します。
func ownedBy(w window.Window, sessionID string) bool {
	if w.Client() == event.OpenCode {
		return false
	}
	is := func(id *string) bool { return id != nil && *id == sessionID }

	if w.Client() == event.Claude {
		return is(w.ClaudeSessionID)
	}

	return w.ClaudeSessionID == nil && w.CodexTranscript != nil && *w.CodexTranscript != "" && is(w.CodexSessionID)
}
