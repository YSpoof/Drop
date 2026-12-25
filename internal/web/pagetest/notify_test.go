package pagetest

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/chromedp"

	"drop/internal/web/enginetest"
)

func (d *deployment) allowNotifications(t *testing.T, p *tab, setting browser.PermissionSetting) {
	t.Helper()
	_, err := chromedp.CallBrowser(p.Context(), browser.SetPermission, browser.SetPermissionParams{
		Permission: &browser.PermissionDescriptor{Name: "notifications"},
		Setting:    setting,
		Origin:     d.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
}

// inWorker evaluates an expression in the running service worker of the site.
func inWorker[T any](t *testing.T, p *tab, expression string) T {
	t.Helper()
	targets, err := chromedp.Targets(p.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, info := range targets {
		if info.Type != "service_worker" || !strings.HasPrefix(info.URL, p.site.URL) {
			continue
		}
		ctx, cancel := chromedp.NewContext(p.Context(), chromedp.WithTargetID(info.TargetID), chromedp.WithDetachOnCancel())
		defer cancel()
		value, err := chromedp.Run(ctx, chromedp.Evaluate[T](expression, chromedp.EvalAwaitPromise))
		if err != nil {
			t.Fatalf("evaluate %s in the worker: %v", expression, err)
		}
		return value
	}
	t.Fatal("no service worker runs")
	panic("unreachable")
}

const shownNotifications = `navigator.serviceWorker.ready
	.then((registration) => registration.getNotifications())
	.then((all) => all.map(({title, body, tag}) => [title, body, tag].join("|")))`

func notifyWith(title, body string) string {
	return `(async () => ` + moduleOf("notify.js") + `.notify("` + title + `", {body: "` + body + `"}))()`
}

// clickNotification does what the browser does at a click, which the protocol
// cannot send. A worker may focus a window only after a real click, so the test
// writes down what it focuses and opens.
const clickNotification = `(async () => {
	const calls = [];
	WindowClient.prototype.focus = async function () { calls.push("focus " + new URL(this.url).search); };
	Clients.prototype.openWindow = async (address) => { calls.push("open " + address); };
	const [notification] = await registration.getNotifications();
	const click = new NotificationEvent("notificationclick", {notification});
	const work = [];
	click.waitUntil = (promise) => work.push(promise);
	self.dispatchEvent(click);
	await Promise.all(work);
	calls.push((await registration.getNotifications()).length + " left");
	return calls;
})()`

// Covers "Finish notification" as far as the worker shows it, and "Activating a
// notification" with two open pages and after the page is gone.
func TestNotification(t *testing.T) {
	d := deploy(t, app())
	other, p := d.tab(t), d.tab(t)
	other.open(t, "/?other")
	p.open(t, "/?this")
	d.allowNotifications(t, p, browser.PermissionSettingGranted)

	for _, body := range []string{"1 arquivo recebido", "12 arquivos recebidos"} {
		if !enginetest.Eval[bool](t, p.Page, notifyWith("Transferências concluídas", body)) {
			t.Fatal("no notification")
		}
	}
	want := []string{"Transferências concluídas|12 arquivos recebidos|transfersEnded"}
	if got := enginetest.Eval[[]string](t, p.Page, shownNotifications); !slices.Equal(got, want) {
		t.Errorf("notifications %q, want %q", got, want)
	}
	if got, want := inWorker[[]string](t, other, clickNotification), []string{"focus ?this", "0 left"}; !slices.Equal(got, want) {
		t.Errorf("a click did %q, want %q", got, want)
	}

	enginetest.Eval[bool](t, p.Page, notifyWith("a", "b"))
	p.Close()
	other.until(t, `true`)
	if got, want := inWorker[[]string](t, other, clickNotification), []string{"open /", "0 left"}; !slices.Equal(got, want) {
		t.Errorf("a click without the page did %q, want %q", got, want)
	}
}

func TestNotificationNotAllowed(t *testing.T) {
	d := deploy(t, app())
	p := d.tab(t)
	p.open(t, "/")
	d.allowNotifications(t, p, browser.PermissionSettingDenied)
	if enginetest.Eval[bool](t, p.Page, notifyWith("a", "b")) {
		t.Error("a notification although the user refused")
	}
	if got := enginetest.Eval[[]string](t, p.Page, shownNotifications); len(got) != 0 {
		t.Errorf("notifications %q", got)
	}
}

// Covers "Browser without a usable service worker": without any, and with the
// worker for v1, which does not answer.
func TestNotificationByThePage(t *testing.T) {
	withoutOwnWorker := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == ownWorker {
			http.NotFound(w, r)
			return
		}
		app().ServeHTTP(w, r)
	})
	d := deploy(t, withoutOwnWorker)
	p := d.tab(t)
	p.visit(t, "/")
	p.until(t, started+` && document.readyState === "complete"`)
	d.allowNotifications(t, p, browser.PermissionSettingGranted)

	// The page shows it, a click focuses the window, and it is closed.
	show := `(async () => {
		const calls = [];
		const Shown = Notification;
		window.Notification = class extends Shown {
			constructor(title, options) {
				super(title, options);
				calls.push(title + "|" + options.body + "|" + options.tag);
				window.shown = this;
			}
			close() { calls.push("close"); super.close(); }
		};
		window.focus = () => calls.push("focus");
		const start = performance.now();
		const done = await ` + moduleOf("notify.js") + `.notify("a", {body: "b"});
		const took = performance.now() - start;
		window.shown.dispatchEvent(new Event("click"));
		window.Notification = Shown;
		return {done, took, calls};
	})()`
	type result struct {
		Done  bool     `json:"done"`
		Took  float64  `json:"took"`
		Calls []string `json:"calls"`
	}
	check := func(worker string, least, most float64) {
		t.Helper()
		got := enginetest.Eval[result](t, p.Page, show)
		if !got.Done || !slices.Equal(got.Calls, []string{"a|b|transfersEnded", "focus", "close"}) {
			t.Errorf("%s: %+v", worker, got)
		}
		if got.Took < least || got.Took > most {
			t.Errorf("%s: shown after %.0f ms", worker, got.Took)
		}
		t.Logf("%s: shown after %.0f ms", worker, got.Took)
	}
	check("no worker", 0, 900)
	enginetest.Eval[any](t, p.Page, `navigator.serviceWorker.register("`+v1Worker+`").then(() => navigator.serviceWorker.ready).then(() => {})`)
	p.until(t, controlledBy(v1Worker))
	check("worker for v1", 990, 1500)
	d.browser.Problems() // the worker that is missing on purpose
}
