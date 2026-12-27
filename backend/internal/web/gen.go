// Package web exposes build-time, content-addressed static assets and build
// metadata for the rendered HTML shell.
//
// Regenerate the embedded assets after editing templates/post.css,
// templates/email.js or templates/markpost.svg:
//
//	go generate ./internal/web
package web

//go:generate go run ../../cmd/buildcss
