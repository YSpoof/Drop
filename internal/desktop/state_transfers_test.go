package desktop

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"drop/internal/config"
	"drop/internal/rtc"
	"drop/internal/transfer"
)

func TestStateEndOfAllTransfers(t *testing.T) {
	ended := func(received, delivered, failed int) transfersEndedEvent {
		return transfersEndedEvent{Received: received, Delivered: delivered, Failed: failed}
	}
	start := func(t *testing.T) *stateTest {
		s := newStateTest(t)
		s.linkedGuest()
		s.on(ownFile("own"))
		return s
	}
	wantEnded := func(t *testing.T, got []feedMessage, events ...any) {
		t.Helper()
		want(t, only[transfersEndedEvent](got), events...)
	}
	t.Run("Mixed end", func(t *testing.T) {
		s := start(t)
		s.on(pulled("own")...)
		s.on(offer("e"), received("e", transfer.StatePulled))
		for _, id := range []string{"a", "b", "c", "d"} {
			s.on(downloaded(id)...)
		}
		s.on(ownState("own", transfer.StateDelivered))
		wantEnded(t, s.pass(time.Minute))
		s.on(received("e", transfer.StateFailed))
		wantEnded(t, s.pass(quietTime-1))
		wantEnded(t, s.pass(1), ended(4, 1, 1))
		wantEnded(t, s.pass(time.Minute))
	})
	t.Run("Another transfer within the second", func(t *testing.T) {
		s := start(t)
		s.on(downloaded("a")...)
		wantEnded(t, s.pass(900*time.Millisecond))
		s.on(offer("b"), received("b", transfer.StatePulled))
		wantEnded(t, s.pass(time.Minute))
		s.on(received("b", transfer.StateDone))
		wantEnded(t, s.pass(quietTime), ended(2, 0, 0))
	})
	t.Run("Tick that comes too late", func(t *testing.T) {
		s := start(t)
		s.on(downloaded("a")...)
		s.clock = s.clock.Add(time.Minute)
		wantEnded(t, s.on(downloaded("b")...), ended(1, 0, 0))
	})
	t.Run("Failed file that is pulled again", func(t *testing.T) {
		s := start(t)
		s.on(offer("a"), received("a", transfer.StatePulled), received("a", transfer.StateFailed))
		s.on(received("a", transfer.StatePulled), received("a", transfer.StateDone))
		wantEnded(t, s.pass(quietTime), ended(1, 0, 0))
	})
	t.Run("Link lost in between", func(t *testing.T) {
		s := start(t)
		s.on(offer("a"), received("a", transfer.StatePulled))
		s.on(pulled("own")...)
		s.on(linkOver, ownState("own", transfer.StateOffered), received("a", transfer.StateInterrupted), linkDown, linkAgain)
		wantEnded(t, s.pass(time.Minute))
		s.on(append(opened("device"), ownState("own", transfer.StateDelivered))...)
		s.on(received("a", transfer.StatePulled), received("a", transfer.StateDone))
		wantEnded(t, s.pass(quietTime), ended(1, 1, 0))
	})
	t.Run("Link lost with own files only", func(t *testing.T) {
		s := start(t)
		s.on(pulled("own")...)
		s.on(linkOver, ownState("own", transfer.StateOffered))
		wantEnded(t, s.pass(time.Minute)) // until the session has noticed it
		s.on(linkDown)
		wantEnded(t, s.pass(time.Minute))
		s.on(lost)
		wantEnded(t, s.pass(quietTime), ended(0, 0, 1))
	})
	t.Run("Link lost after a stop of the peer", func(t *testing.T) {
		s := start(t)
		s.on(offer("a"), received("a", transfer.StatePulled))
		s.on(append(pulled("own"), ownState("own", transfer.StateOffered))...)
		s.pass(500 * time.Millisecond)
		s.on(linkOver, received("a", transfer.StateInterrupted), linkDown, sessionOver("a"), lost)
		wantEnded(t, s.pass(quietTime), ended(0, 0, 1))
	})
	t.Run("Link lost half a second after the only file was stopped", func(t *testing.T) {
		s := start(t)
		s.on(append(pulled("own"), ownState("own", transfer.StateOffered))...)
		s.pass(500 * time.Millisecond)
		s.on(linkOver, linkDown)
		wantEnded(t, s.pass(time.Minute), ended(0, 0, 0))
		s.on(lost)
		wantEnded(t, s.pass(time.Minute))
	})
	t.Run("Session ends with unfinished files", func(t *testing.T) {
		s := start(t)
		for _, id := range []string{"a", "b", "c"} {
			s.on(downloaded(id)...)
		}
		s.on(offer("d"), received("d", transfer.StatePulled))
		s.on(pulled("own")...)
		s.on(linkOver, ownState("own", transfer.StateOffered), received("d", transfer.StateInterrupted), linkDown)
		s.pass(time.Minute)
		want(t, s.on(sessionOver("d"), lost), sessionOver("d"), lost)
		wantEnded(t, s.pass(quietTime), ended(3, 0, 2))
		want(t, only[ownStateEvent](s.attach()), ownState("own", transfer.StateOffered))
	})
	t.Run("Session ended by the user", func(t *testing.T) {
		s := start(t)
		s.on(pulled("own")...)
		s.on(linkOver, ownState("own", transfer.StateOffered))
		wantEnded(t, s.pass(3*time.Second)) // while the server is slow
		s.on(rtc.SessionEnded{Outcome: rtc.OutcomeEnded})
		wantEnded(t, s.pass(quietTime), ended(0, 0, 1))
	})
	t.Run("Session with an own file only ended by the peer", func(t *testing.T) {
		s := start(t)
		s.on(append(pulled("own"), linkOver, ownState("own", transfer.StateOffered))...)
		wantEnded(t, s.pass(3*time.Second)) // while the server is slow
		s.on(rtc.SessionEnded{Outcome: rtc.OutcomeEnded})
		wantEnded(t, s.pass(quietTime), ended(0, 0, 1))
	})
	t.Run("Session ended by the peer", func(t *testing.T) {
		s := start(t)
		s.on(offer("a"), received("a", transfer.StatePulled))
		s.on(pulled("own")...)
		s.on(linkOver, ownState("own", transfer.StateOffered), sessionOver("a"))
		wantEnded(t, s.pass(3*time.Second))
		s.on(rtc.SessionEnded{Outcome: rtc.OutcomeEnded})
		wantEnded(t, s.pass(quietTime), ended(0, 0, 2))
	})
	t.Run("Link with another device", func(t *testing.T) {
		s := start(t)
		s.on(downloaded("a")...)
		s.on(offer("b"), received("b", transfer.StatePulled))
		s.on(pulled("own")...)
		s.on(linkOver, ownState("own", transfer.StateOffered), received("b", transfer.StateInterrupted), linkDown)
		wantEnded(t, s.pass(time.Minute))
		s.on(opened("other")...)
		wantEnded(t, s.pass(quietTime), ended(1, 0, 2))
	})
	t.Run("Another device begins before the event of its link", func(t *testing.T) {
		s := start(t)
		s.on(offer("a"), received("a", transfer.StatePulled), linkOver, received("a", transfer.StateInterrupted), linkDown)
		s.on(transfer.LinkOpened{DeviceID: "other"}, offer("b"), received("b", transfer.StatePulled))
		s.on(pulled("own")...)
		s.on(linkTo("other", rtc.LinkConnected))
		wantEnded(t, s.pass(time.Minute))
		s.on(received("b", transfer.StateDone), ownState("own", transfer.StateDelivered))
		wantEnded(t, s.pass(quietTime), ended(1, 1, 1))
	})
	t.Run("First device resumes before the event of its link", func(t *testing.T) {
		s := start(t)
		s.on(offer("a"), received("a", transfer.StatePulled), linkOver, received("a", transfer.StateInterrupted), linkDown)
		s.on(append(opened("other"), linkOver, linkTo("other", rtc.LinkReconnecting))...)
		wantEnded(t, s.pass(quietTime), ended(0, 0, 1))
		s.on(transfer.LinkOpened{DeviceID: "device"}, received("a", transfer.StatePulled), linkUp)
		s.on(received("a", transfer.StateReceiving))
		wantEnded(t, s.pass(time.Minute))
		s.on(received("a", transfer.StateDone))
		wantEnded(t, s.pass(quietTime), ended(1, 0, 0))
	})
	t.Run("Only a text", func(t *testing.T) {
		s := start(t)
		s.on(transfer.OfferReceived{ID: "a", Kind: transfer.KindText, Text: "Hi"}, transfer.ReceivedState{ID: "a", State: transfer.StateDone})
		s.on(transfer.OwnItem{ID: "b", Kind: transfer.KindText, Text: "Hi"}, ownState("b", transfer.StateDelivered))
		wantEnded(t, s.pass(time.Minute))
	})
	t.Run("Only stopped files", func(t *testing.T) {
		s := start(t)
		s.on(offer("a"), received("a", transfer.StatePulled), received("a", transfer.StateAvailable))
		wantEnded(t, s.pass(quietTime), ended(0, 0, 0))
	})
	t.Run("Stopped, declined, dismissed and removed", func(t *testing.T) {
		s := start(t)
		s.on(ownFile("b"), ownFile("c"), offer("a"), received("a", transfer.StatePulled))
		s.on(slices.Concat(pulled("own"), pulled("b"), pulled("c"))...)
		s.on(ownState("own", transfer.StateOffered), ownState("b", transfer.StateDeclined))
		s.on(transfer.OwnItemRemoved{ID: "c"}, received("a", transfer.StateDismissed))
		wantEnded(t, s.pass(quietTime), ended(0, 0, 0))
	})
	t.Run("Sender reloads during a download", func(t *testing.T) {
		s := start(t)
		s.on(offer("a"), received("a", transfer.StatePulled), linkOver, received("a", transfer.StateInterrupted), linkDown)
		s.on(opened("device")...)
		s.on(transfer.OfferRemoved{ID: "a"})
		wantEnded(t, s.pass(quietTime), ended(0, 0, 1))
	})
	t.Run("Offer removed that nobody pulled", func(t *testing.T) {
		s := start(t)
		s.on(offer("a"), transfer.OfferRemoved{ID: "a"})
		wantEnded(t, s.pass(time.Minute))
	})
	t.Run("Restarted peer offers the file again", func(t *testing.T) {
		s := start(t)
		s.on(offer("a"), received("a", transfer.StatePulled), linkOver, received("a", transfer.StateInterrupted), linkDown)
		s.on(opened("device")...)
		again := offer("b")
		again.Replaces = "a"
		s.on(again)
		wantEnded(t, s.pass(time.Minute))
		s.on(received("b", transfer.StatePulled), received("b", transfer.StateDone))
		wantEnded(t, s.pass(quietTime), ended(1, 0, 0))
	})
	t.Run("Delivered file that is pulled again", func(t *testing.T) {
		s := start(t)
		delivered := ownState("own", transfer.StateDelivered)
		s.on(append(pulled("own"), delivered)...)
		wantEnded(t, s.pass(quietTime), ended(0, 1, 0))
		s.on(append(pulled("own"), delivered)...)
		wantEnded(t, s.pass(quietTime), ended(0, 0, 0))
	})
	t.Run("Without a page", func(t *testing.T) {
		s := start(t)
		s.on(downloaded("a")...)
		s.clock = s.clock.Add(time.Minute)
		wantEnded(t, s.attach())
		wantEnded(t, s.pass(time.Minute))
	})
}

func TestStateStatistics(t *testing.T) {
	delivered := ownState("own", transfer.StateDelivered)
	t.Run("File received while the page reloads", func(t *testing.T) {
		s := newStateTest(t)
		s.setStats(config.TransferStats{DownloadFiles: 2, DownloadBytes: 5})
		s.on(downloaded("a")...)
		if s.totals != (config.TransferStats{DownloadFiles: 1, DownloadBytes: 10}) {
			t.Errorf("counted %v", s.totals)
		}
		want(t, only[statsEvent](s.attach()), statsEvent{DownloadFiles: 3, DownloadBytes: 15})
	})
	t.Run("Peer restarted", func(t *testing.T) {
		s := newStateTest(t)
		s.linkedGuest()
		s.on(ownFile("own"))
		s.on(append(pulled("own"), delivered)...)
		s.on(linkOver, linkDown, transfer.LinkOpened{DeviceID: "device"}, ownState("own", transfer.StateOffered), linkUp, delivered)
		if s.totals != (config.TransferStats{UploadFiles: 1, UploadBytes: 100}) {
			t.Errorf("counted %v", s.totals)
		}
	})
	t.Run("Confirmation lost with the link", func(t *testing.T) {
		s := newStateTest(t)
		s.linkedGuest()
		s.on(ownFile("own"))
		s.on(append(pulled("own"), linkOver, ownState("own", transfer.StateOffered), linkDown, lost)...)
		s.startSession("guest", "4821")
		s.on(append(opened("device"), delivered)...)
		if s.totals != (config.TransferStats{UploadFiles: 1, UploadBytes: 100}) {
			t.Errorf("counted %v", s.totals)
		}
	})
	t.Run("Files that a receiver already held", func(t *testing.T) {
		s := newStateTest(t)
		s.linkedGuest()
		s.on(offer("a"), received("a", transfer.StateDone), ownFile("own"), delivered)
		// Another device has what the first one got only a part of.
		s.on(ownFile("b"), ownState("b", transfer.StateQueued), ownState("b", transfer.StateSending))
		s.on(linkOver, ownState("b", transfer.StateOffered), linkDown)
		s.on(opened("other")...)
		s.on(ownState("b", transfer.StateDelivered))
		if s.totals != (config.TransferStats{}) {
			t.Errorf("counted %v", s.totals)
		}
	})
	t.Run("Texts", func(t *testing.T) {
		s := newStateTest(t)
		s.on(transfer.OfferReceived{ID: "a", Kind: transfer.KindText, Text: "Hi"}, transfer.ReceivedState{ID: "a", State: transfer.StateDone})
		s.on(transfer.OwnItem{ID: "b", Kind: transfer.KindText, Text: "Hi"}, ownState("b", transfer.StateDelivered))
		if s.totals != (config.TransferStats{}) {
			t.Errorf("counted %v", s.totals)
		}
	})
	t.Run("Pulled again by the same device", func(t *testing.T) {
		s := newStateTest(t)
		s.linkedGuest()
		s.on(ownFile("own"))
		s.on(append(pulled("own"), delivered)...)
		s.on(append(pulled("own"), delivered)...)
		if s.totals != (config.TransferStats{UploadFiles: 1, UploadBytes: 100}) {
			t.Errorf("counted %v", s.totals)
		}
	})
	t.Run("Two devices", func(t *testing.T) {
		s := newStateTest(t)
		s.linkedGuest()
		s.on(ownFile("own"))
		s.on(append(pulled("own"), delivered, linkOver, linkDown)...)
		s.on(transfer.LinkOpened{DeviceID: "other"}, ownState("own", transfer.StateOffered), linkTo("other", rtc.LinkConnected))
		s.on(append(pulled("own"), delivered)...)
		if s.totals != (config.TransferStats{UploadFiles: 2, UploadBytes: 200}) {
			t.Errorf("counted %v", s.totals)
		}
	})
	t.Run("At most once per second", func(t *testing.T) {
		s := newStateTest(t)
		var got []feedMessage
		for n := range 30 { // in 3 seconds
			got = append(got, s.on(downloaded(fmt.Sprint(n))...)...)
			got = append(got, s.pass(100*time.Millisecond)...)
		}
		got = only[statsEvent](append(got, s.pass(time.Minute)...))
		if len(got) != 4 || got[3] != feedMessage(statsEvent{DownloadFiles: 30, DownloadBytes: 300}) {
			t.Errorf("got %v", got)
		}
	})
	t.Run("Reset", func(t *testing.T) {
		s := newStateTest(t)
		s.on(downloaded("a")...)
		s.setStats(config.TransferStats{})
		want(t, only[statsEvent](s.pass(time.Second)), statsEvent{})
	})
}
