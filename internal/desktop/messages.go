package desktop

// The messages between the app and its page: the events and commands of
// session-feed that a native engine has, and those of the desktop app alone.

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"drop/internal/config"
	"drop/internal/rtc"
	"drop/internal/signaling"
	"drop/internal/transfer"
)

// Reasons of commandFailedEvent.
const (
	// reasonState: the session does not allow the command.
	reasonState = "state"
	// reasonText: the text is empty or too long.
	reasonText = "text"
	// reasonInvalid: unknown type, or a missing or wrong field.
	reasonInvalid = "invalid"
	// reasonUnsupported: this system does not have what the command changes.
	reasonUnsupported = "unsupported"
	// reasonBusy: a dialog is open already.
	reasonBusy = "busy"
	// reasonGone: the item or its file does not exist any more.
	reasonGone = "gone"
	// reasonSystem: the system refused the action or did not answer in time.
	reasonSystem = "system"
	// reasonFolder: the download folder cannot be used.
	reasonFolder = "folder"
)

const (
	// maxDropped is how many objects a batch of the page may hold.
	maxDropped = 500
	// maxInteger is the largest whole number that the page can hold exactly.
	maxInteger = 1<<53 - 1
)

// feedMessage is an event or a command. Its fields without a value are absent
// in JSON, and a pointer stands for a number or a truth value that can be
// absent.
type feedMessage interface {
	messageType() string
}

// Events of session-feed. Those with the fields of an event of the engine or of
// the session have them in the same order, so that feedEvent can convert them.
type (
	resetEvent    struct{}
	resetEndEvent struct{}

	settingsEvent struct {
		AutoDownload bool   `json:"autoDownload"`
		Name         string `json:"name"`
	}

	sessionStartedEvent struct {
		Role string `json:"role"`
		Code string `json:"code,omitzero"` // of a guest
		// Linked is set only when the event is repeated.
		Linked bool `json:"linked,omitzero"`
	}
	serverEvent struct {
		State         string `json:"state"`
		ClientVersion int    `json:"clientVersion,omitzero"`
		Version       string `json:"version,omitzero"`
	}
	codeEvent struct {
		Code string `json:"code"`
	}
	joinFailedEvent struct {
		Reason     string `json:"reason"`
		RetryAfter int    `json:"retryAfter,omitzero"`
	}
	linkStateEvent struct {
		State       string `json:"state"`
		DeviceID    string `json:"deviceId,omitzero"`
		PeerName    string `json:"peerName,omitzero"`
		LAN         *bool  `json:"lan,omitzero"` // nil while the peer is unknown
		Peer        string `json:"peer,omitzero"`
		Reason      string `json:"reason,omitzero"`
		PeerVersion int    `json:"peerVersion,omitzero"`
	}
	sessionEndedEvent struct {
		Outcome     string `json:"outcome"`
		Reason      string `json:"reason,omitzero"`
		RetryAfter  int    `json:"retryAfter,omitzero"`
		PeerVersion int    `json:"peerVersion,omitzero"`
	}

	ownItemEvent struct {
		ID      string `json:"id"`
		AddedID string `json:"addedId"`
		Kind    string `json:"kind"`
		Name    string `json:"name,omitzero"`
		Size    *int64 `json:"size,omitzero"` // nil for a text
		Text    string `json:"text,omitzero"`
	}
	ownStateEvent struct {
		ID      string         `json:"id"`
		AddedID string         `json:"addedId"`
		State   transfer.State `json:"state"`
		Reason  string         `json:"reason,omitzero"`
	}
	ownItemRemovedEvent struct {
		ID      string `json:"id"`
		AddedID string `json:"addedId"`
	}
	addedProblemEvent struct {
		AddedID string `json:"addedId"`
		Path    string `json:"path"`
		Reason  string `json:"reason"`
	}
	offerReceivedEvent struct {
		ID       string `json:"id"`
		Kind     string `json:"kind"`
		Name     string `json:"name,omitzero"`
		Size     *int64 `json:"size,omitzero"` // nil for a text, as Held
		Held     *int64 `json:"held,omitzero"`
		Text     string `json:"text,omitzero"`
		Replaces string `json:"replaces,omitzero"`
	}
	receivedStateEvent struct {
		ID      string         `json:"id"`
		State   transfer.State `json:"state"`
		Reason  string         `json:"reason,omitzero"`
		SavedAs string         `json:"savedAs,omitzero"`
	}
	offerRemovedEvent struct {
		ID string `json:"id"`
	}
	progressEvent struct {
		ID    string `json:"id"`
		Own   bool   `json:"own"`
		Bytes int64  `json:"bytes"`
		Size  int64  `json:"size"`
	}
	transfersEndedEvent struct {
		Received  int `json:"received"`
		Delivered int `json:"delivered"`
		Failed    int `json:"failed"`
	}
	// commandFailedEvent has an empty Command when the page sent something that
	// names none.
	commandFailedEvent struct {
		Command string `json:"command"`
		Reason  string `json:"reason"`
	}
)

// Events that only the desktop app has.
type (
	desktopInfoEvent struct {
		Platform       string `json:"platform"` // linux or windows
		Window         string `json:"window"`   // app or tab
		Version        string `json:"version"`
		ComputerName   string `json:"computerName"`
		SiteOrigin     string `json:"siteOrigin"`
		DownloadDir    string `json:"downloadDir"`
		DownloadDirSet bool   `json:"downloadDirSet"` // the user chose it
		DownloadDirOK  bool   `json:"downloadDirOk"`
		MenuEntry      *bool  `json:"menuEntry,omitzero"`  // nil except on Linux
		UpdateLink     string `json:"updateLink,omitzero"` // of a newer release
	}
	pageValuesEvent struct {
		Values map[string]string `json:"values"`
	}
	// statsEvent converts from config.TransferStats.
	statsEvent struct {
		UploadBytes   int64 `json:"uploadBytes"`
		DownloadBytes int64 `json:"downloadBytes"`
		UploadFiles   int64 `json:"uploadFiles"`
		DownloadFiles int64 `json:"downloadFiles"`
	}
	desktopFolderEvent struct {
		AddedID string `json:"addedId"`
		Name    string `json:"name"`
		Removed bool   `json:"removed,omitzero"`
	}
	reminderEvent   struct{}
	dropResultEvent struct {
		Batch int64 `json:"batch"`
		// Refused has the positions, from 0, of the objects that were not added.
		Refused []int `json:"refused"`
	}
	detachedEvent struct{}
	quittingEvent struct{}
)

// Commands of session-feed. All fields of a command are required.
type (
	hostCommand struct{}
	joinCommand struct {
		Code string `json:"code"`
	}
	endCommand     struct{}
	addTextCommand struct {
		Text string `json:"text"`
	}
	removeCommand struct {
		IDs idList `json:"ids"` // of own items and of everything added at once
	}
	pullCommand struct {
		IDs idList `json:"ids"`
	}
	stopCommand struct {
		IDs idList `json:"ids"`
	}
	dismissCommand struct {
		IDs idList `json:"ids"`
	}
	clearCommand           struct{}
	setAutoDownloadCommand struct {
		On bool `json:"on"`
	}
	setNameCommand struct {
		Name string `json:"name"`
	}
)

// Commands that only the desktop app has.
type (
	pickFilesCommand  struct{}
	pickFolderCommand struct{}
	droppedCommand    struct {
		Batch int64 `json:"batch"`
		Count int   `json:"count"`
	}
	showInFolderCommand struct {
		ID string `json:"id"`
	}
	openDownloadsCommand    struct{}
	pickDownloadDirCommand  struct{}
	resetDownloadDirCommand struct{}
	setMenuEntryCommand     struct {
		On bool `json:"on"`
	}
	openLinkCommand struct {
		URL string `json:"url"`
	}
	resetStatsCommand    struct{}
	closeReminderCommand struct{}
	setPageValueCommand  struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	raiseCommand struct{}
	quitCommand  struct{}
)

func (resetEvent) messageType() string          { return "reset" }
func (resetEndEvent) messageType() string       { return "resetEnd" }
func (settingsEvent) messageType() string       { return "settings" }
func (sessionStartedEvent) messageType() string { return "sessionStarted" }
func (serverEvent) messageType() string         { return "server" }
func (codeEvent) messageType() string           { return "code" }
func (joinFailedEvent) messageType() string     { return "joinFailed" }
func (linkStateEvent) messageType() string      { return "linkState" }
func (sessionEndedEvent) messageType() string   { return "sessionEnded" }
func (ownItemEvent) messageType() string        { return "ownItem" }
func (ownStateEvent) messageType() string       { return "ownState" }
func (ownItemRemovedEvent) messageType() string { return "ownItemRemoved" }
func (addedProblemEvent) messageType() string   { return "addedProblem" }
func (offerReceivedEvent) messageType() string  { return "offerReceived" }
func (receivedStateEvent) messageType() string  { return "receivedState" }
func (offerRemovedEvent) messageType() string   { return "offerRemoved" }
func (progressEvent) messageType() string       { return "progress" }
func (transfersEndedEvent) messageType() string { return "transfersEnded" }
func (commandFailedEvent) messageType() string  { return "commandFailed" }

func (desktopInfoEvent) messageType() string   { return "desktopInfo" }
func (pageValuesEvent) messageType() string    { return "pageValues" }
func (statsEvent) messageType() string         { return "stats" }
func (desktopFolderEvent) messageType() string { return "desktopFolder" }
func (reminderEvent) messageType() string      { return "reminder" }
func (dropResultEvent) messageType() string    { return "dropResult" }
func (detachedEvent) messageType() string      { return "detached" }
func (quittingEvent) messageType() string      { return "quitting" }

// idList refuses a null, which a list of strings would take as an empty one.
type idList []string

func (l *idList) UnmarshalJSON(data []byte) error {
	var ids []*string
	if err := json.Unmarshal(data, &ids, replaceInvalid); err != nil {
		return err
	}
	*l = make(idList, len(ids))
	for i, id := range ids {
		if id == nil {
			return errors.New("desktop: null in a list of identifiers")
		}
		(*l)[i] = *id
	}
	return nil
}

func (hostCommand) messageType() string            { return "host" }
func (joinCommand) messageType() string            { return "join" }
func (endCommand) messageType() string             { return "end" }
func (addTextCommand) messageType() string         { return "addText" }
func (removeCommand) messageType() string          { return "remove" }
func (pullCommand) messageType() string            { return "pull" }
func (stopCommand) messageType() string            { return "stop" }
func (dismissCommand) messageType() string         { return "dismiss" }
func (clearCommand) messageType() string           { return "clear" }
func (setAutoDownloadCommand) messageType() string { return "setAutoDownload" }
func (setNameCommand) messageType() string         { return "setName" }

func (pickFilesCommand) messageType() string        { return "pickFiles" }
func (pickFolderCommand) messageType() string       { return "pickFolder" }
func (droppedCommand) messageType() string          { return "dropped" }
func (showInFolderCommand) messageType() string     { return "showInFolder" }
func (openDownloadsCommand) messageType() string    { return "openDownloads" }
func (pickDownloadDirCommand) messageType() string  { return "pickDownloadDir" }
func (resetDownloadDirCommand) messageType() string { return "resetDownloadDir" }
func (setMenuEntryCommand) messageType() string     { return "setMenuEntry" }
func (openLinkCommand) messageType() string         { return "openLink" }
func (resetStatsCommand) messageType() string       { return "resetStats" }
func (closeReminderCommand) messageType() string    { return "closeReminder" }
func (setPageValueCommand) messageType() string     { return "setPageValue" }
func (raiseCommand) messageType() string            { return "raise" }
func (quitCommand) messageType() string             { return "quit" }

// newSettings returns the settings event for the stored values. A name of only
// white space counts as none.
func newSettings(autoDownload bool, name string) settingsEvent {
	if strings.TrimSpace(name) == "" {
		name = ""
	}
	return settingsEvent{AutoDownload: autoDownload, Name: name}
}

// replaceInvalid turns what is not valid Unicode into U+FFFD instead of failing:
// a path on Linux and a text of the page can hold such characters.
var replaceInvalid = jsontext.AllowInvalidUTF8(true)

// encodeMessage returns the JSON object of a message, with the type first.
func encodeMessage(m feedMessage) ([]byte, error) {
	body, err := json.Marshal(m, replaceInvalid)
	if err != nil {
		return nil, fmt.Errorf("desktop: encode %s: %w", m.messageType(), err)
	}
	out := []byte(`{"type":"` + m.messageType() + `"`)
	if len(body) > len("{}") {
		out = append(out, ',')
	}
	return append(out, body[1:]...), nil
}

// decodeCommand parses a message of the page. It ignores unknown fields. A
// command that is refused for what it holds comes back as the answer to it, and
// then the first result is nil.
func decodeCommand(data []byte) (feedMessage, *commandFailedEvent) {
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(data, &head, replaceInvalid) != nil {
		return nil, &commandFailedEvent{Reason: reasonInvalid}
	}
	command := decodeFields(head.Type, data)
	reason := reasonInvalid
	if command != nil {
		reason = refusal(command)
	}
	if reason != "" {
		return nil, &commandFailedEvent{Command: head.Type, Reason: reason}
	}
	return command, nil
}

// decodeFields returns nil for an unknown type, which those that exist only in a
// browser are too, and for a missing field or one of another type.
func decodeFields(name string, data []byte) feedMessage {
	switch name {
	case "host":
		return hostCommand{}
	case "join":
		return decodeAs[joinCommand](data, "code")
	case "end":
		return endCommand{}
	case "addText":
		return decodeAs[addTextCommand](data, "text")
	case "remove":
		return decodeAs[removeCommand](data, "ids")
	case "pull":
		return decodeAs[pullCommand](data, "ids")
	case "stop":
		return decodeAs[stopCommand](data, "ids")
	case "dismiss":
		return decodeAs[dismissCommand](data, "ids")
	case "clear":
		return clearCommand{}
	case "setAutoDownload":
		return decodeAs[setAutoDownloadCommand](data, "on")
	case "setName":
		return decodeAs[setNameCommand](data, "name")
	case "pickFiles":
		return pickFilesCommand{}
	case "pickFolder":
		return pickFolderCommand{}
	case "dropped":
		return decodeAs[droppedCommand](data, "batch", "count")
	case "showInFolder":
		return decodeAs[showInFolderCommand](data, "id")
	case "openDownloads":
		return openDownloadsCommand{}
	case "pickDownloadDir":
		return pickDownloadDirCommand{}
	case "resetDownloadDir":
		return resetDownloadDirCommand{}
	case "setMenuEntry":
		return decodeAs[setMenuEntryCommand](data, "on")
	case "openLink":
		return decodeAs[openLinkCommand](data, "url")
	case "resetStats":
		return resetStatsCommand{}
	case "closeReminder":
		return closeReminderCommand{}
	case "setPageValue":
		return decodeAs[setPageValueCommand](data, "key", "value")
	case "raise":
		return raiseCommand{}
	case "quit":
		return quitCommand{}
	default:
		return nil
	}
}

// decodeAs parses a command of type T, or returns nil. A field that is null
// counts as missing.
func decodeAs[T feedMessage](data []byte, required ...string) feedMessage {
	var command T
	var fields map[string]jsontext.Value
	if json.Unmarshal(data, &command, replaceInvalid) != nil || json.Unmarshal(data, &fields, replaceInvalid) != nil {
		return nil
	}
	for _, name := range required {
		if kind := fields[name].Kind(); kind == 0 || kind == 'n' {
			return nil
		}
	}
	return command
}

// refusal returns the reason why the values of a command are not accepted, or
// nothing.
func refusal(command feedMessage) string {
	valid := true
	switch c := command.(type) {
	case joinCommand:
		valid = signaling.ValidCode(c.Code)
	case addTextCommand:
		// The engine measures the text that it would offer.
		if size := len(transfer.CleanText(c.Text)); size == 0 || size > transfer.MaxTextSize {
			return reasonText
		}
	case droppedCommand:
		valid = c.Batch >= 0 && c.Batch <= maxInteger && c.Count >= 0 && c.Count <= maxDropped
	case openLinkCommand:
		valid = checkLink(c.URL) == nil
	case setPageValueCommand:
		valid = len(c.Key) <= config.MaxPageKeyBytes && len(c.Value) <= config.MaxPageValueBytes
	}
	if !valid {
		return reasonInvalid
	}
	return ""
}

// feedEvent returns the message for an event of the engine or of the session, or
// nil for one that the page does not know.
func feedEvent(event any) feedMessage {
	switch e := event.(type) {
	case transfer.OwnItem:
		m := ownItemEvent{ID: e.ID, AddedID: e.AddedID, Kind: e.Kind, Name: e.Name, Text: e.Text}
		if e.Kind == transfer.KindFile {
			m.Size = &e.Size
		}
		return m
	case transfer.OwnState:
		return ownStateEvent(e)
	case transfer.OwnItemRemoved:
		return ownItemRemovedEvent(e)
	case transfer.AddedProblem:
		return addedProblemEvent(e)
	case transfer.OfferReceived:
		m := offerReceivedEvent{ID: e.ID, Kind: e.Kind, Name: e.Name, Text: e.Text, Replaces: e.Replaces}
		if e.Kind == transfer.KindFile {
			m.Size, m.Held = &e.Size, &e.Held
		}
		return m
	case transfer.ReceivedState:
		return receivedStateEvent(e)
	case transfer.OfferRemoved:
		return offerRemovedEvent(e)
	case transfer.Progress:
		return progressEvent(e)
	case rtc.Server:
		return serverEvent(e)
	case rtc.Code:
		return codeEvent(e)
	case rtc.JoinFailed:
		return joinFailedEvent(e)
	case rtc.LinkState:
		m := linkStateEvent{
			State: e.State, DeviceID: e.DeviceID, PeerName: e.PeerName,
			Peer: e.Peer, Reason: e.Reason, PeerVersion: e.PeerVersion,
		}
		// The name arrives together with what LAN says.
		if e.PeerName != "" {
			m.LAN = &e.LAN
		}
		return m
	case rtc.SessionEnded:
		return sessionEndedEvent(e)
	default:
		return nil
	}
}
