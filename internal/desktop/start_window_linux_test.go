package desktop

import (
	"bufio"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"drop/internal/desktop/window"
)

// closingBrowsers are the names under which the test binary is a browser, and
// the command during which its user closes the window.
var closingBrowsers = map[string]string{
	"closesDuringOpen": "Target.attachToTarget",
	"closesDuringLoad": "Page.navigate",
}

func init() {
	if last := closingBrowsers[filepath.Base(os.Args[0])]; last != "" {
		actAsBrowser(last)
		syscall.Exit(0)
	}
}

// actAsBrowser answers on the DevTools pipe until the command last. The window is
// then closed, and the browser ends with Browser.close or its pipe.
func actAsBrowser(last string) {
	time.AfterFunc(time.Minute, func() { syscall.Exit(5) })
	in, out := bufio.NewReader(os.NewFile(3, "in")), os.NewFile(4, "out")
	say := func(format string, args ...any) { fmt.Fprintf(out, format+"\x00", args...) }
	for {
		frame, err := in.ReadBytes(0)
		if err != nil {
			return
		}
		var command struct {
			ID     int64  `json:"id"`
			Method string `json:"method"`
		}
		if json.Unmarshal(frame[:len(frame)-1], &command) != nil {
			syscall.Exit(6)
		}
		result := "{}"
		switch command.Method {
		case "Browser.getVersion":
			result = `{"product":"Chrome/119.0.6045.105"}`
		case "Target.getTargets":
			result = `{"targetInfos":[{"targetId":"T","type":"page","url":"data:text/html,Drop"}]}`
		case "Target.attachToTarget":
			say(`{"method":"Target.attachedToTarget","params":{"sessionId":"S"}}`)
			result = `{"sessionId":"S"}`
		case "Network.setCookie":
			result = `{"success":true}`
		case "Browser.close":
			return
		}
		if command.Method == last {
			say(`{"method":"Target.detachedFromTarget","params":{"sessionId":"S","targetId":"T"}}`)
			continue
		}
		say(`{"id":%d,"result":%s}`, command.ID, result)
	}
}

// A window that is closed during the start ends the app without a message and
// without another browser.
func TestWholeAppWindowClosedDuringTheStart(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for name := range closingBrowsers {
		t.Run(name, func(t *testing.T) {
			wa := newWholeApp(t, nil)
			path := filepath.Join(t.TempDir(), name)
			if err := os.Symlink(self, path); err != nil {
				t.Fatal(err)
			}
			wa.options.browsers = func() []window.Browser { return []window.Browser{{Kind: window.Chrome, Path: path}} }
			wa.start()
			wa.ends(0, "")
			wa.isFree()
			if len(wa.opened) != 0 {
				t.Error("the default browser was opened")
			}
			if log := wa.log(); !strings.Contains(log, "msg=browser path="+path+" version=Chrome/119.0.6045.105") {
				t.Errorf("log = %s", log)
			}
		})
	}
}
