package window

import "testing"

func TestRaisingTheWindow(t *testing.T) {
	s, _ := openReal(t, "Drop", nil)
	r := s.browserOf(t)
	evaluate(t, r, "globalThis.mark = 'kept'; ''")
	type window struct {
		ID     int `json:"windowId"`
		Bounds struct {
			State string `json:"windowState"`
		} `json:"bounds"`
	}
	state := func() (w window) {
		t.Helper()
		if err := r.pipe.call(t.Context(), "", "Browser.getWindowForTarget", map[string]string{"targetId": r.target}, &w); err != nil {
			t.Fatal(err)
		}
		return w
	}
	minimize := map[string]any{"windowId": state().ID, "bounds": map[string]string{"windowState": "minimized"}}
	if err := r.pipe.call(t.Context(), "", "Browser.setWindowBounds", minimize, nil); err != nil {
		t.Fatal(err)
	}
	if got := state().Bounds.State; got != "minimized" {
		t.Fatalf("state %q before", got)
	}
	for range 2 { // minimized, and already in front
		if err := s.Raise(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := state().Bounds.State; got != "normal" {
			t.Errorf("state %q", got)
		}
	}
	if got := evaluate(t, r, "globalThis.mark"); got != "kept" {
		t.Errorf("the page lost its state: %q", got)
	}
	s.expectNothing(t)
	s.end(t)
}

func TestNotificationsAreAllowed(t *testing.T) {
	s, _ := openReal(t, "Drop", nil)
	r := s.browserOf(t)
	if got := evaluate(t, r, "Notification.permission"); got != "granted" {
		t.Errorf("permission %q", got)
	}
	got := evaluate(t, r, `new Promise(done => {
		const shown = new Notification("Drop");
		shown.onshow = () => done("show");
		shown.onerror = () => done("error");
		setTimeout(done, 5000, "nothing");
	})`)
	if got != "show" {
		t.Errorf("event of the notification: %s", got)
	}
	s.end(t)
}
