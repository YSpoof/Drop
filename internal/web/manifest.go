package web

import (
	"encoding/json/v2"

	"drop/internal/text"
	"drop/internal/web/assets"
)

// startAddress identifies the installed app. It is the start address of v1, so
// an installed v1 becomes v2 in place. It must never change.
const startAddress = "/?utm_medium=PWA&utm_source=launcher"

// appColour is the light base-200 of the theme, the ground of the page.
const appColour = "#eff2f8"

type manifestImage struct {
	Src        string `json:"src"`
	Sizes      string `json:"sizes"`
	Type       string `json:"type"`
	Purpose    string `json:"purpose,omitzero"`
	FormFactor string `json:"form_factor,omitzero"`
}

type sharedFiles struct {
	Name   string   `json:"name"`
	Accept []string `json:"accept"`
}

type shareTarget struct {
	Action  string `json:"action"`
	Method  string `json:"method"`
	Enctype string `json:"enctype"`
	Params  struct {
		Files sharedFiles `json:"files"`
	} `json:"params"`
}

type webManifest struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	ShortName       string          `json:"short_name"`
	Description     string          `json:"description"`
	Lang            string          `json:"lang"`
	StartURL        string          `json:"start_url"`
	Display         string          `json:"display"`
	BackgroundColor string          `json:"background_color"`
	ThemeColor      string          `json:"theme_color"`
	Icons           []manifestImage `json:"icons"`
	Screenshots     []manifestImage `json:"screenshots"`
	ShareTarget     shareTarget     `json:"share_target"`
}

// manifest returns the web manifest. The share target is that of v1, because
// Android reads a changed manifest only some time later.
func manifest() []byte {
	icon := func(name, sizes, purpose string) manifestImage {
		return manifestImage{Src: assets.Static.URL("media/" + name), Sizes: sizes, Type: "image/png", Purpose: purpose}
	}
	screenshot := func(name, sizes, form string) manifestImage {
		return manifestImage{Src: assets.Static.URL("media/" + name), Sizes: sizes, Type: "image/webp", FormFactor: form}
	}
	share := shareTarget{
		Action:  "/web-share-catcher/?utm_medium=PWA&utm_source=share",
		Method:  "POST",
		Enctype: "multipart/form-data",
	}
	share.Params.Files = sharedFiles{Name: "files", Accept: []string{"*/*"}}

	body, err := json.Marshal(webManifest{
		ID:              startAddress,
		Name:            text.AppName,
		ShortName:       text.AppName,
		Description:     text.WebDescription,
		Lang:            "pt-BR",
		StartURL:        startAddress,
		Display:         "standalone",
		BackgroundColor: appColour,
		ThemeColor:      appColour,
		// The drop lies inside the area that every mask leaves visible.
		Icons: []manifestImage{
			icon("icon192.png", "192x192", "any"),
			icon("icon512.png", "512x512", "any"),
			icon("icon192.png", "192x192", "maskable"),
			icon("icon512.png", "512x512", "maskable"),
		},
		Screenshots: []manifestImage{
			screenshot("screenshotNarrow.webp", "720x1280", "narrow"),
			screenshot("screenshotWide.webp", "1280x720", "wide"),
		},
		ShareTarget: share,
	})
	if err != nil {
		panic(err) // strings always marshal
	}
	return body
}
