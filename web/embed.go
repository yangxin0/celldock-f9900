// Package web is the page, inside the program.
package web

import "embed"

//go:embed index.html app.css app.js inter.woff2
var Files embed.FS
