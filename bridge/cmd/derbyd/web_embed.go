//go:build derby_web

package main

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed all:web
var bundle embed.FS

func packagedWeb() http.Handler {
	root, _ := fs.Sub(bundle, "web")
	return webApp(root)
}
