package webui

import "github.com/cplieger/go/httpserver/v3"

//go:generate go run ./bundle -pages
//go:generate go run ./bundle

// APIPrefix is the API's path prefix, which no page may sit at or under.
const APIPrefix = "/api"

// Pages are the client router's routes (web/src/route-path.ts), each
// answering its shell; any other path answers index.html with 404. The
// bundle's committed page files are rendered from this table, and a bundle
// whose files no longer match it fails to build.
var Pages = []httpserver.Page{
	{Name: "overview", Pattern: "/{$}"},
	{Name: "library", Pattern: "/library"},
	{Name: "entry", Pattern: "/entry/{id}"},
	{Name: "finding", Pattern: "/findings/{finding}"},
	{Name: "activity", Pattern: "/activity"},
	{Name: "releases", Pattern: "/releases"},
	{Name: "settings", Pattern: "/settings"},
	{Name: "settingsPart", Pattern: "/settings/{part}"},
	{Name: "setup", Pattern: "/setup"},
	{Name: "setupStep", Pattern: "/setup/{step}"},
	{Name: "account", Pattern: "/account"},
	{Name: "signIn", Pattern: "/sign-in", Shell: "sign-in.html"},
}
