package webserver

import (
	"embed"
	"io/fs"
	"net/http"
)

// uiAssets is the compiled stylesheet and the scripts the pages load.
// scripts/ui.sh writes app.css with the Tailwind standalone executable.
// htmx.min.js is vendored. Nothing here is installed with Node.
//
//go:embed uiassets/app.css uiassets/htmx.min.js uiassets/settings.js uiassets/skills.js uiassets/app.js uiassets/behaviour.js
var uiAssets embed.FS

func uiAssetsHandler() http.Handler {
	sub, err := fs.Sub(uiAssets, "uiassets")
	if err != nil {
		panic(err)
	}
	return http.StripPrefix("/static/", http.FileServer(http.FS(sub)))
}
