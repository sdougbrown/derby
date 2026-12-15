//go:build !derby_web

package main

import "net/http"

func packagedWeb() http.Handler { return webApp(nil) }
