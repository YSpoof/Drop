package main

import (
	"errors"
	"strings"

	"drop/internal/text"
	"drop/internal/transfer"
	"drop/internal/tui"
)

// resolved reports whether the transfer of an own file has ended.
func (u *upload) resolved() bool {
	return u.state == tui.OwnDelivered || u.state == tui.OwnDeclined || u.state == tui.OwnFailed
}

// pending reports whether a download is running or waiting. An offer is
// pulled at once, and an interrupted download waits for its sender.
func (d *download) pending() bool {
	return d.state != tui.ReceivedDone && d.state != tui.ReceivedFailed
}

// complete reports whether quick mode has done what it was started for: it had
// files and no folder to send, each of them was delivered, declined or failed,
// and no download is left or can still be among the first offers of the peer.
func (q *quick) complete() bool {
	if !q.connected || q.offering || len(q.launch.options.files) == 0 || len(q.launch.options.folders) > 0 {
		return false
	}
	for _, u := range q.uploads {
		if !u.resolved() {
			return false
		}
	}
	for _, d := range q.downloads {
		if d.pending() {
			return false
		}
	}
	return true
}

// result says what did not arrive, when quick mode ends by itself or by the
// peer. It is nil when everything did.
func (q *quick) result() error {
	undelivered := 0
	for _, u := range q.uploads {
		if u.state != tui.OwnDelivered {
			undelivered++
		}
	}
	var reasons []string
	if undelivered > 0 {
		reasons = append(reasons, text.NotDelivered(undelivered))
	}
	if failed := len(q.failed); failed > 0 {
		reasons = append(reasons, text.DownloadsFailed(failed))
	}
	if reasons == nil {
		return nil
	}
	return errors.New(strings.Join(reasons, "; "))
}

// sessionEnded prints how the session ended. Downloads that are left have
// failed. Only an end by the peer leaves the result to the transfers.
func (q *quick) sessionEnded(e tui.SessionEndedEvent) error {
	if e.Outcome == tui.OutcomeEnded {
		q.out(text.SessionEnded(e.Outcome))
	}
	q.failPending(text.FailReason("sessionEnded"))
	if e.Outcome == tui.OutcomeEnded {
		return q.result()
	}
	if e.Outcome == tui.OutcomeLost && !q.connected {
		return errors.New(text.CodeLapsed)
	}
	return errors.New(tui.OutcomeText(e, transfer.ProtocolVersion, q.downloadLink))
}
