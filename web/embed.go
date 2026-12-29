// Package web holds the files of the hub's page.
package web

import "embed"

// Files are the files that the server gives to the browser. index.html is a template that gets the hub.
//
//go:embed index.html style.css app.js logic.js icon.svg
var Files embed.FS
