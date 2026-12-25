package window

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/url"
)

// targetInfo is what the browser tells about a page.
type targetInfo struct {
	ID   string `json:"targetId"`
	Type string `json:"type"`
	URL  string `json:"url"`
}

// guard keeps the window on its origin and makes it the only page of the
// browser. It also denies downloads and lets the page show notifications.
func (r *running) guard(ctx context.Context) error {
	r.pipe.on("", "Fetch.requestPaused", r.checkDocument)
	r.pipe.on("", "Target.targetInfoChanged", r.noticeStraying())
	r.pipe.on("", "Target.targetCreated", r.closeOtherPage)
	r.pipe.on("", "Target.targetInfoChanged", r.closeOtherPage) // it can become a page later

	requests := map[string]string{"urlPattern": "*", "resourceType": "Document", "requestStage": "Request"}
	responses := map[string]string{"urlPattern": "*", "resourceType": "Document", "requestStage": "Response"}
	if err := r.ask(ctx, "", "Fetch.enable", map[string]any{"patterns": []any{requests, responses}}, nil); err != nil {
		return err
	}
	if err := r.ask(ctx, "", "Browser.setDownloadBehavior", map[string]string{"behavior": "deny"}, nil); err != nil {
		return err
	}
	notifications := map[string]any{
		"permission": map[string]string{"name": "notifications"}, "setting": "granted", "origin": r.origin,
	}
	if err := r.ask(ctx, "", "Browser.setPermission", notifications, nil); err != nil {
		r.log.Warn("the page cannot show notifications", "error", err) // it works without them
	}
	// The browser also names the pages that exist already.
	return r.ask(ctx, "", "Target.setDiscoverTargets", map[string]bool{"discover": true}, nil)
}

// checkDocument answers for document requests and their responses, which the
// browser holds until then. It covers pages, frames and redirects. It also keeps
// the status of the page, which no script can change.
func (r *running) checkDocument(params jsontext.Value) {
	var event struct {
		RequestID string `json:"requestId"`
		FrameID   string `json:"frameId"`
		Request   struct {
			URL string `json:"url"`
		} `json:"request"`
		Status int64 `json:"responseStatusCode"` // 0 for a request
	}
	if json.Unmarshal(params, &event, lenient) != nil {
		return
	}
	origin := originOf(event.Request.URL)
	if origin != r.origin {
		r.log.Warn("document blocked", "origin", origin)
		// Any other reason would replace the page by an error page.
		blocked := map[string]string{"requestId": event.RequestID, "errorReason": "Aborted"}
		_ = r.pipe.send("", "Fetch.failRequest", blocked) // fails only at the end of the pipe
		return
	}
	_ = r.pipe.send("", "Fetch.continueRequest", map[string]string{"requestId": event.RequestID})
	if event.FrameID == r.target { // the main frame has the name of its page
		r.status.Store(event.Status)
	}
}

// noticeStraying returns the handler that notices when the window leaves its
// origin without a request, such as back to the page it opened with.
func (r *running) noticeStraying() func(jsontext.Value) {
	arrived := false
	return func(params jsontext.Value) {
		info, ok := infoOf(params)
		if !ok || info.ID != r.target {
			return
		}
		before := arrived
		arrived = originOf(info.URL) == r.origin
		if before && !arrived {
			signal(r.strayed)
		}
	}
}

// closeOtherPage closes every page beside the window: a welcome page, one that
// the page opened, and a new window that the user asked for.
func (r *running) closeOtherPage(params jsontext.Value) {
	if info, ok := infoOf(params); ok && info.Type == "page" && info.ID != r.target {
		_ = r.pipe.send("", "Target.closeTarget", map[string]string{"targetId": info.ID})
	}
}

func infoOf(params jsontext.Value) (info targetInfo, ok bool) {
	var event struct {
		Info targetInfo `json:"targetInfo"`
	}
	err := json.Unmarshal(params, &event, lenient)
	return event.Info, err == nil
}

// originOf returns scheme, host and port of an address. For an address without a
// host it returns only the scheme.
func originOf(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}
