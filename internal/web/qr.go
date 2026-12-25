package web

import (
	"fmt"
	"net/http"
	"strings"

	"rsc.io/qr"

	"drop/internal/signaling"
)

// quietZone is the white margin around a QR code, in modules.
const quietZone = 4

// qrCode answers /qr?c=<code> with the QR code of the share link of that code.
func qrCode(origin func(*http.Request) string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code, base := r.URL.Query().Get("c"), origin(r)
		if !signaling.ValidCode(code) || base == "" {
			http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
			return
		}
		symbol, err := qr.Encode(base+shareQuery+code, qr.M)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "image/svg+xml")
		fmt.Fprint(w, drawQR(symbol))
	})
}

// drawQR draws the dark modules as one path, a rectangle for each run in a row.
func drawQR(symbol *qr.Code) string {
	var path strings.Builder
	for y := range symbol.Size {
		for x := 0; x < symbol.Size; x++ {
			start := x
			for symbol.Black(x, y) {
				x++
			}
			if run := x - start; run > 0 {
				fmt.Fprintf(&path, "M%d %dh%dv1h-%dz", start+quietZone, y+quietZone, run, run)
			}
		}
	}
	size := symbol.Size + 2*quietZone
	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges">`+
		`<rect width="%d" height="%d" fill="#fff"/><path d="%s"/></svg>`, size, size, size, size, path.String())
}
