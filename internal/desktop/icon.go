package desktop

import _ "embed"

// menuIcon is the icon of the entry in the applications menu, a PNG of 512 by
// 512 pixels: the icon of the web app.
//
//go:embed icon.png
var menuIcon []byte
