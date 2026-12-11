//go:build tools

// Package deps exists only to pin the dependencies later waves will use.
//
// Wave 0 freezes go.mod so that no later agent has to touch it: every library
// the roadmap calls for is imported here, under the `tools` build tag, which
// keeps `go mod tidy` from dropping it while keeping it out of the shipped
// binary. When a wave starts using a library for real, its import here can be
// deleted.
package deps

import (
	_ "github.com/PuerkitoBio/goquery"
	_ "github.com/bmatcuk/doublestar/v4"
	_ "github.com/fsnotify/fsnotify"
	_ "github.com/itchyny/gojq"
	_ "github.com/ohler55/ojg/oj"
	_ "github.com/slack-go/slack"
	_ "google.golang.org/protobuf/proto"
)
