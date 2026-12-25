package main

import (
	"path/filepath"

	"drop/internal/config"
	"drop/internal/text"
	"drop/internal/transfer"
	"drop/internal/tui"
)

// folder is an added folder, as the engine names what is in it.
type folder struct{ base, root string }

// newFolder is the folder added from path. Names begin with the name it was
// given, also when that is a symbolic link, while the paths of the engine lead
// through none.
func newFolder(path string) folder {
	chosen, err := filepath.Abs(path)
	if err != nil {
		chosen = path
	}
	root, err := filepath.EvalSymlinks(chosen)
	if err != nil {
		root = chosen
	}
	return folder{base: text.Clean(filepath.Base(chosen)), root: text.Clean(root)}
}

// name is the name of the item of the file at path.
func (f folder) name(path string) string {
	rel, err := filepath.Rel(f.root, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(filepath.Join(f.base, rel))
}

// upload is an own file.
type upload struct {
	name string
	// state is a tui.Own state, or "" until the file is offered.
	state string
}

// download is an item of the peer.
type download struct {
	name string
	size int64
	// state is a tui.Received state.
	state string
}

// file is what quick mode can tell a content of the peer by.
type file struct {
	name string
	size int64
}

// apply prints and records an event. The events come from a tui.Queue, which
// made their names safe to show.
func (q *quick) apply(e tui.Event) {
	switch e := e.(type) {
	case tui.ServerEvent:
		q.server(e)
	case tui.CodeEvent:
		q.newCode(e.Code)
	case tui.LinkStateEvent:
		q.linkState(e)
	case tui.AddedProblemEvent:
		q.addedProblem(e)
	case tui.OwnItemEvent:
		q.ownItem(e)
	case tui.OwnStateEvent:
		q.ownState(e)
	case tui.OwnItemRemovedEvent:
		q.ownItemRemoved(e)
	case tui.OfferReceivedEvent:
		q.offerReceived(e)
	case tui.OffersEndedEvent:
		q.offering = false
	case tui.OfferRemovedEvent:
		q.offerRemoved(e)
	case tui.ReceivedStateEvent:
		q.receivedState(e)
	}
}

// server prints the update notice. Losing the server matters until a peer is
// connected: afterwards the state of the link says what the user loses.
func (q *quick) server(e tui.ServerEvent) {
	if e.Connected && !q.notified && config.UpdateAvailable(e.ClientVersion) {
		q.notified = true
		q.warn(text.UpdateAvailable(q.downloadLink))
	}
	if q.connected || e.Connected != q.serverLost {
		return
	}
	q.serverLost = !e.Connected
	if q.serverLost {
		q.out(text.ServerLost)
	} else {
		q.out(text.ConnectionRestored)
	}
}

func (q *quick) newCode(code string) {
	code = text.Clean(code)
	if code == q.code {
		return
	}
	first := q.code == ""
	q.code = code
	q.out(text.CodeLabel(code))
	q.out(text.LinkLabel(q.launch.server.ShareLink(code)))
	if first && q.deps.rawMode != nil {
		q.out(text.PressCopy)
	}
}

func (q *quick) linkState(e tui.LinkStateEvent) {
	q.offering = e.State == tui.LinkConnected
	switch e.State {
	case tui.LinkConnecting:
		switch {
		case e.Reason == "away":
			q.out(text.HostAway)
		case !q.lost:
			q.out(text.LinkState(e.State))
		}
	case tui.LinkConnected:
		q.peer = e.PeerName
		if q.lost && e.Peer != "new" {
			q.out(text.ConnectionRestored)
		} else {
			q.out(text.PeerConnected(e.PeerName))
		}
		q.lost, q.connected = false, true
		if e.DeviceID != q.device {
			// The device before this one may never return.
			q.device = e.DeviceID
			q.failPending(text.NoLongerOffered)
		}
	case tui.LinkReconnecting:
		if !q.lost {
			q.lost = true
			q.out(text.ConnectionLost)
		}
	case tui.LinkWaiting:
		q.lost = false
		sentence := tui.WaitingText(e, transfer.ProtocolVersion, q.downloadLink)
		if e.Reason == "left" {
			q.out(sentence)
		} else {
			q.warn(sentence)
		}
	}
}

// addPaths offers the files and folders of the command line.
func (q *quick) addPaths() {
	for _, path := range q.launch.options.files {
		id := q.session.AddFile(path)
		q.files[id] = true
		q.uploads[id] = &upload{name: text.Clean(filepath.Base(path))}
	}
	for _, path := range q.launch.options.folders {
		q.folders[q.session.AddFolder(path)] = newFolder(path)
		q.out(text.Watching(text.Clean(path)))
	}
}

func (q *quick) addedProblem(e tui.AddedProblemEvent) {
	q.warn(text.AddedProblem(e.Reason, e.Path))
	if e.Reason != "read" && e.Reason != "name" {
		return // the folder is offered, by this addition or by an earlier one
	}
	name := e.Path
	if added, ok := q.folders[e.AddedID]; ok {
		name = added.name(e.Path)
	}
	q.uploads[q.uploadKey(e.AddedID, name)] = &upload{name: name, state: tui.OwnFailed}
}

// uploadKey is where uploads holds the file of that name.
func (q *quick) uploadKey(addedID, name string) string {
	if q.files[addedID] {
		return addedID
	}
	return addedID + "/" + name
}

func (q *quick) ownItem(e tui.OwnItemEvent) {
	u := &upload{name: e.Name, state: tui.OwnOffered}
	q.uploads[q.uploadKey(e.AddedID, e.Name)], q.items[e.ID] = u, u
}

// ownItemRemoved forgets a file of a folder that was removed before its
// delivery: it is gone, or comes back as a new item. A file from the command
// line stays. The engine reports with an AddedProblemEvent when it is gone.
func (q *quick) ownItemRemoved(e tui.OwnItemRemovedEvent) {
	u := q.items[e.ID]
	if u == nil {
		return
	}
	delete(q.items, e.ID)
	key := q.uploadKey(e.AddedID, u.name)
	if _, inFolder := q.folders[e.AddedID]; inFolder && u.state != tui.OwnDelivered && q.uploads[key] == u {
		delete(q.uploads, key)
	}
}

func (q *quick) ownState(e tui.OwnStateEvent) {
	u := q.items[e.ID]
	if u == nil {
		return
	}
	previous := u.state
	u.state = e.State
	switch e.State {
	case tui.OwnSending:
		if previous != tui.OwnSending {
			q.out(text.Sending(u.name))
		}
	case tui.OwnDelivered:
		q.out(text.Delivered(u.name))
	case tui.OwnDeclined:
		q.out(text.Declined(u.name))
	case tui.OwnFailed:
		q.warn(text.SendFailed(u.name, text.FailReason(e.Reason)))
		if e.Reason == "changed" {
			u.state = tui.OwnOffered // its new version follows
		}
	}
}

func (q *quick) offerReceived(e tui.OfferReceivedEvent) {
	known := q.downloads[e.ID]
	if known != nil && (known.state == tui.ReceivedDone || known.state == tui.ReceivedFailed) {
		// Offered again after a reconnection. A failed download stays failed
		// until the engine reports that it pulls it.
		return
	}
	delete(q.downloads, e.Replaces)
	if q.refused[file{e.Name, e.Size}] {
		q.session.Pull(e.ID)
	}
	if q.downloads[e.ID] == nil {
		q.order = append(q.order, e.ID)
	}
	d := &download{name: e.Name, size: e.Size, state: tui.ReceivedAvailable}
	q.downloads[e.ID] = d
	if e.Kind == tui.KindText {
		d.state = tui.ReceivedDone
		q.out(text.TextFrom(q.peer))
		q.out(text.CleanBlock(e.Text))
	}
}

func (q *quick) offerRemoved(e tui.OfferRemovedEvent) {
	d := q.downloads[e.ID]
	if d == nil || d.state == tui.ReceivedDone {
		return
	}
	if d.state != tui.ReceivedFailed {
		q.failDownload(d, text.NoLongerOffered)
	}
}

func (q *quick) receivedState(e tui.ReceivedStateEvent) {
	d := q.downloads[e.ID]
	if d == nil || d.state == tui.ReceivedDone {
		return
	}
	switch e.State {
	case tui.ReceivedDone:
		q.out(text.Received(e.SavedAs, d.size))
		d.state = e.State
		delete(q.failed, d.name)
	case tui.ReceivedFailed:
		q.refused[file{d.name, d.size}] = true
		q.failDownload(d, text.FailReason(e.Reason))
	default:
		d.state = e.State
	}
}

// failPending counts the downloads that are left as failed.
func (q *quick) failPending(reason string) {
	for _, id := range q.order {
		if d := q.downloads[id]; d != nil && d.pending() {
			q.failDownload(d, reason)
		}
	}
}

func (q *quick) failDownload(d *download, reason string) {
	d.state = tui.ReceivedFailed
	q.failed[d.name] = true
	q.warn(text.DownloadFailed(d.name, reason))
}
