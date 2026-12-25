package window

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// stoppedFrames returns the frames that stop loading: their document is there, or
// was blocked.
func stoppedFrames(t *testing.T, r *running) <-chan string {
	t.Helper()
	stopped := make(chan string, 100)
	r.pipe.on(r.session, "Page.frameStoppedLoading", func(params jsontext.Value) {
		var event struct {
			FrameID string `json:"frameId"`
		}
		_ = json.Unmarshal(params, &event, lenient)
		stopped <- event.FrameID
	})
	if err := r.pipe.call(t.Context(), r.session, "Page.enable", nil, nil); err != nil {
		t.Fatal(err)
	}
	return stopped
}

func TestWindowStaysOnTheLocalPage(t *testing.T) {
	s, server := openReal(t, `<p id="page">Drop</p>`, nil)
	r := s.browserOf(t)
	foreign := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("the other server got %s", r.URL)
	}))
	defer foreign.Close()
	evaluate(t, r, "globalThis.mark = 'kept'; ''")
	stopped := stoppedFrames(t, r)
	expectSamePage := func(t *testing.T) {
		t.Helper()
		if got := evaluate(t, r, "location.href + ' ' + globalThis.mark + ' ' + page.textContent"); got != server.URL+"/ kept Drop" {
			t.Errorf("page %q", got)
		}
		if got := pagesOf(t, r); !slices.Equal(got, []string{server.URL + "/"}) {
			t.Errorf("pages %q", got)
		}
	}
	for _, address := range []string{foreign.URL + "/", "https://example.com/", "file:///etc/passwd"} {
		t.Run(address, func(t *testing.T) {
			// As a script of the page, and as the browser itself.
			evaluate(t, r, "try { location.href = '"+address+"' } catch {} ''")
			if !strings.HasPrefix(address, "file:") { // the page itself refuses this one at once
				if frame := receive(t, stopped); frame != r.target {
					t.Errorf("frame %q stopped", frame)
				}
			}
			expectSamePage(t)
			var loaded struct {
				ErrorText string `json:"errorText"`
			}
			err := r.pipe.call(t.Context(), r.session, "Page.navigate", map[string]string{"url": address}, &loaded)
			t.Log(loaded.ErrorText, err)
			if frame := receive(t, stopped); frame != r.target {
				t.Errorf("frame %q stopped", frame)
			}
			expectSamePage(t)
		})
	}
	t.Run("redirect", func(t *testing.T) {
		evaluate(t, r, "location.href = '/away?to="+foreign.URL+"/'; ''")
		if got := receive(t, server.requests); !strings.HasPrefix(got, "/away") {
			t.Errorf("request %q", got)
		}
		if frame := receive(t, stopped); frame != r.target {
			t.Errorf("frame %q stopped", frame)
		}
		expectSamePage(t)
	})
	t.Run("frame", func(t *testing.T) {
		evaluate(t, r, `{
			const frame = document.createElement("iframe");
			frame.src = "`+foreign.URL+`/";
			document.body.append(frame);
		} ''`)
		for receive(t, stopped) == r.target { // the page can stop once more
		}
		evaluate(t, r, "document.querySelector('iframe').remove(); ''")
		expectSamePage(t)
	})
	s.expectNothing(t)
	s.end(t)
}

func TestStrayedWindowReturns(t *testing.T) {
	s, server := openReal(t, "Drop", nil)
	r := s.browserOf(t)
	for name, leave := range map[string]func(){
		"back":  func() { evaluate(t, r, "void history.back()") },
		"blank": func() { evaluate(t, r, "void (location.href = 'about:blank')") },
		"browser page": func() {
			if err := r.pipe.send(r.session, "Page.navigate", map[string]string{"url": "chrome://version/"}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Log(name)
		leave()
		server.expectLoad(t)
		// The browser names the page already while it waits for the server. The
		// window hands out its browser again when the server has answered.
		s.browserOf(t)
		eventually(t, "the window shows the page", func() bool { return slices.Equal(pagesOf(t, r), []string{server.URL + "/"}) })
	}
	s.expectNothing(t)
	if len(server.requests) != 0 {
		t.Errorf("the page was loaded once more: %q", <-server.requests)
	}
	s.end(t)
}

func TestOpenedPagesAreClosed(t *testing.T) {
	s, server := openReal(t, "Drop", nil)
	r := s.browserOf(t)
	opened, closed := make(chan string, 100), make(chan string, 100)
	r.pipe.on("", "Target.targetCreated", func(params jsontext.Value) {
		if info, _ := infoOf(params); info.Type == "page" { // the browser also has targets of its own
			opened <- info.ID
		}
	})
	r.pipe.on("", "Target.targetDestroyed", func(params jsontext.Value) {
		var event struct {
			ID string `json:"targetId"`
		}
		_ = json.Unmarshal(params, &event, lenient)
		closed <- event.ID
	})
	for _, script := range []string{
		"void window.open('https://example.com/')",
		"void window.open('/other')",
		"void window.open('about:blank', '', 'width=300,height=300')",
		"const a = document.createElement('a'); a.href = '/link'; a.target = '_blank'; a.click()",
	} {
		evaluate(t, r, "{"+script+"}; ''")
		for page := receive(t, opened); receive(t, closed) != page; {
		}
		if got := pagesOf(t, r); !slices.Equal(got, []string{server.URL + "/"}) {
			t.Errorf("%s: pages %q", script, got)
		}
	}
	s.expectNothing(t)
	s.end(t)
}

func TestDownloadsAreDenied(t *testing.T) {
	s, _ := openReal(t, `<a id="link" href="/file">x</a><a id="direct" href="/file" download="direct.bin">x</a>`, nil)
	r := s.browserOf(t)
	answered := make(chan struct{}, 100)
	r.pipe.on("", "Fetch.requestPaused", func(params jsontext.Value) {
		if strings.Contains(string(params), "responseStatusCode") {
			answered <- struct{}{}
		}
	})
	// In this order, because the browser can ignore the click on a download while
	// the other link still loads.
	for _, script := range []string{"direct.click(); ''", "link.click(); ''"} {
		evaluate(t, r, script)
		receive(t, answered)
	}
	// The same clicks do store a file when it is allowed.
	allowed := t.TempDir()
	params := map[string]string{"behavior": "allow", "downloadPath": allowed}
	if err := r.pipe.call(t.Context(), "", "Browser.setDownloadBehavior", params, nil); err != nil {
		t.Fatal(err)
	}
	evaluate(t, r, "link.click(); ''")
	eventually(t, "the allowed download is stored", func() bool {
		return slices.Equal(filesBelow(t, allowed), []string{filepath.Join(allowed, "report.bin")})
	})
	for _, dir := range []string{r.profile, os.Getenv("HOME")} {
		for _, file := range filesBelow(t, dir) {
			if strings.HasSuffix(file, ".bin") || strings.HasSuffix(file, ".crdownload") {
				t.Errorf("stored %s", file)
			}
		}
	}
	s.end(t)
}
