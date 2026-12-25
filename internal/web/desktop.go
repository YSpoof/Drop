package web

import "drop/internal/text"

// The part of the bridge that only the page of the desktop app uses. The structs
// follow the rules of those in shell.go.
type (
	// Desktop is what the page knows about the desktop app that it belongs to. On
	// the public page all of it is empty. Window is app or tab, for the default
	// browser. MenuEntry is added, missing or "" where the system has none.
	Desktop struct {
		Window         string
		Platform       string
		SiteOrigin     string
		DownloadDir    string
		DownloadDirSet bool // the user chose it
		DownloadDirOk  bool
		MenuEntry      string
		UpdateLink     string // of a newer release
		Folders        []DesktopFolder
		// Away says why the app does not answer, or "": connectionLost, appEnded,
		// quitting or detached, as ui/desktopFeed.js tells it.
		Away string
	}

	// DesktopFolder is an added folder, whose new files are offered too.
	DesktopFolder struct {
		Id   string
		Name string
	}

	// DesktopCommand is a command of the feed that a control of the desktop app
	// asks for. Id belongs to remove, and On to setMenuEntry.
	DesktopCommand struct {
		Type string
		Id   string
		On   bool
	}
)

// The functions below also run in the browser.

func onDesktop(d Desktop) bool { return d.Window != "" }

// isGone says whether this page has no app any more and never gets one again.
func isGone(d Desktop) bool { return d.Away != "" && d.Away != "connectionLost" }

func goneTitle(d Desktop) string {
	switch {
	case d.Away == "detached":
		return text.OpenElsewhere
	case isGone(d):
		return text.AppEnded
	default:
		return ""
	}
}

func goneHint(d Desktop) string {
	switch {
	case d.Away == "detached":
		return text.OpenElsewhereHint
	case isGone(d) && d.Window == "app":
		return text.AppEndedWindow
	case isGone(d):
		return text.AppEndedTab
	default:
		return ""
	}
}

// folderTrouble says why no session can start, or nothing.
func folderTrouble(d Desktop) string {
	if !onDesktop(d) || d.DownloadDirOk {
		return ""
	}
	return text.DownloadDirUnusable(d.DownloadDir)
}

// sessionRuns says whether the feed has a session, during which the download
// folder stays.
func sessionRuns(s Session) bool { return s.Screen != "home" && !isOver(s) }

// tellsUpdate says whether the notice about a newer release shows, which waits
// while a session has a link.
func tellsUpdate(d Desktop, s Session) bool {
	return d.UpdateLink != "" && (s.Screen != "transfer" || isOver(s))
}

// appLink returns the address of the current app for this system. A server that
// refuses the app does not always say that a newer one exists.
func appLink(d Desktop) string {
	switch {
	case !onDesktop(d):
		return ""
	case d.UpdateLink != "":
		return d.UpdateLink
	case d.Platform == "windows":
		return d.SiteOrigin + downloadsPath + "Drop-win_x64.exe"
	default:
		return d.SiteOrigin + downloadsPath + "Drop-linux_x64"
	}
}
