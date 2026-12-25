package dialog

// The portal calls started from internal/portal of SoundSync, a project of the
// same owner, used here under the MIT license.

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/ncruces/zenity"
)

const (
	portalName   = "org.freedesktop.portal.Desktop"
	portalPath   = "/org/freedesktop/portal/desktop"
	fileChooser  = "org.freedesktop.portal.FileChooser"
	requestIface = "org.freedesktop.portal.Request"
	// closeLimit is the longest wait for the portal to close a dialog.
	closeLimit = 2 * time.Second
)

// callLimit is the longest wait for the portal to accept a request. The wait
// for the user after that has no limit. Tests shorten it.
var callLimit = 10 * time.Second

// errNoPortal means that the portal did not open a dialog.
var errNoPortal = errors.New("dialog: no file dialog from the desktop portal")

// System is what a dialog needs from a Linux desktop. The parent window is not
// named, because on Wayland only its owner can do that, so a dialog can open
// behind the window.
type System struct {
	// Bus is the session bus, or nil when there is none. It stays open while a
	// dialog is.
	Bus *dbus.Conn
}

// Files lets the user choose files, starting in the folder dir unless it is
// empty.
func Files(ctx context.Context, system System, title, dir string) ([]string, error) {
	return choose(ctx, system, title, dir, false)
}

// Folder lets the user choose a folder, starting in the folder dir unless it is
// empty.
func Folder(ctx context.Context, system System, title, dir string) (string, error) {
	return first(choose(ctx, system, title, dir, true))
}

// Message shows a message box and returns when the user closed it. The portal
// has none, so it needs qarma, zenity or matedialog.
func Message(ctx context.Context, _ System, kind Kind, title, message string) error {
	return messageWithZenity(kind, message, zenity.Title(title), zenity.Context(ctx))
}

// choose asks the portal, and one of the programs of the zenity package when the
// portal does not open a dialog.
func choose(ctx context.Context, system System, title, dir string, folder bool) ([]string, error) {
	paths, portalErr := askPortal(ctx, system.Bus, title, dir, folder)
	if !errors.Is(portalErr, errNoPortal) {
		return paths, portalErr
	}
	paths, err := selectWithZenity(folder, dir, zenity.Title(title), zenity.Context(ctx))
	if err != nil {
		return nil, errors.Join(portalErr, err)
	}
	return paths, nil
}

// askPortal shows the file chooser of the XDG desktop portal and waits for its
// answer.
func askPortal(ctx context.Context, bus *dbus.Conn, title, dir string, folder bool) ([]string, error) {
	if bus == nil {
		return nil, fmt.Errorf("%w: no session bus", errNoPortal)
	}
	// failed is an error before the dialog is open. The end of ctx is one of the
	// caller, not of the portal.
	failed := func(err error) error {
		if ctx.Err() != nil {
			return fmt.Errorf("dialog: %w", ctx.Err())
		}
		return fmt.Errorf("%w: %w", errNoPortal, err)
	}

	signals := make(chan *dbus.Signal, 8)
	bus.Signal(signals)
	defer bus.RemoveSignal(signals)
	// watch subscribes to one signal until the returned function is called.
	watch := func(options ...dbus.MatchOption) (func(), error) {
		if err := bus.AddMatchSignalContext(ctx, options...); err != nil {
			return nil, failed(err)
		}
		return func() { _ = bus.RemoveMatchSignal(options...) }, nil
	}
	watchResponse := func(request dbus.ObjectPath) (func(), error) {
		return watch(dbus.WithMatchObjectPath(request),
			dbus.WithMatchInterface(requestIface), dbus.WithMatchMember("Response"))
	}

	// The portal derives the path of the request from the name of the caller and
	// the token, so the answer can be watched before the call.
	token := "drop" + rand.Text()
	sender := strings.ReplaceAll(strings.TrimPrefix(bus.Names()[0], ":"), ".", "_")
	expected := dbus.ObjectPath(portalPath + "/request/" + sender + "/" + token)
	stop, err := watchResponse(expected)
	if err != nil {
		return nil, err
	}
	defer stop()
	// A portal that ends never answers.
	stop, err = watch(dbus.WithMatchSender("org.freedesktop.DBus"), dbus.WithMatchMember("NameOwnerChanged"),
		dbus.WithMatchArg(0, portalName))
	if err != nil {
		return nil, err
	}
	defer stop()

	options := map[string]dbus.Variant{
		"handle_token": dbus.MakeVariant(token),
		"modal":        dbus.MakeVariant(true),
	}
	if folder {
		options["directory"] = dbus.MakeVariant(true)
	} else {
		options["multiple"] = dbus.MakeVariant(true)
	}
	if dir != "" {
		// A path is bytes with a final zero here.
		options["current_folder"] = dbus.MakeVariant(append([]byte(dir), 0))
	}
	var request dbus.ObjectPath
	accept, cancel := context.WithTimeout(ctx, callLimit)
	defer cancel()
	call := bus.Object(portalName, portalPath).CallWithContext(accept, fileChooser+".OpenFile", 0, "", title, options)
	if err := call.Store(&request); err != nil {
		if accept.Err() != nil {
			// Without a reply, the portal may still open the dialog.
			closeRequest(bus, expected)
			err = errors.New("no reply from the portal")
		}
		return nil, failed(err)
	}
	// Portals older than the token rule choose another path.
	if request != expected {
		stop, err := watchResponse(request)
		if err != nil {
			closeRequest(bus, request)
			return nil, err
		}
		defer stop()
	}

	for {
		select {
		case <-ctx.Done():
			closeRequest(bus, request)
			return nil, fmt.Errorf("dialog: %w", ctx.Err())
		case signal, ok := <-signals:
			switch {
			case !ok:
				return nil, errors.New("dialog: the session bus was closed")
			case signal.Path == request && signal.Name == requestIface+".Response":
				return readResponse(signal.Body)
			case signal.Name == "org.freedesktop.DBus.NameOwnerChanged" && len(signal.Body) == 3 &&
				signal.Body[0] == portalName && signal.Body[2] == "":
				return nil, errors.New("dialog: the desktop portal ended")
			}
		}
	}
}

// readResponse returns the paths of the answer to a request, none when the user
// cancelled.
func readResponse(body []any) ([]string, error) {
	const chosen, cancelled = 0, 1
	var code uint32
	var results map[string]dbus.Variant
	if err := dbus.Store(body, &code, &results); err != nil {
		return nil, fmt.Errorf("dialog: answer of the portal: %w", err)
	}
	switch code {
	case cancelled:
		return nil, nil
	case chosen:
	default:
		return nil, fmt.Errorf("dialog: the portal failed with code %d", code)
	}
	uris, _ := results["uris"].Value().([]string)
	if len(uris) == 0 {
		return nil, errors.New("dialog: the portal chose nothing")
	}
	paths := make([]string, len(uris))
	for i, uri := range uris {
		var err error
		if paths[i], err = pathFromURI(uri); err != nil {
			return nil, err
		}
	}
	return absolute(paths)
}

// pathFromURI decodes the address of a local file. A "?" or "#" that is not
// encoded would cut the name short, so it is refused.
func pathFromURI(uri string) (string, error) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || u.Host != "" && u.Host != "localhost" || strings.ContainsAny(uri, "?#") {
		return "", errors.New("dialog: the portal chose something that is no local file")
	}
	return u.Path, nil
}

// closeRequest closes the dialog of a request. A failure is ignored, because the
// caller gives up anyway.
func closeRequest(bus *dbus.Conn, request dbus.ObjectPath) {
	ctx, cancel := context.WithTimeout(context.Background(), closeLimit)
	defer cancel()
	_ = bus.Object(portalName, request).CallWithContext(ctx, requestIface+".Close", 0).Err
}
