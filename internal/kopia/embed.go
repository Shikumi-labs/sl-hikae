package kopia

import "embed"

// KopiaVersion is the exact upstream version embedded in every Hikae binary.
const KopiaVersion = "0.23.1"

//go:generate go run ../../cmd/embed-kopia -out assets

//go:embed assets
var embeddedAssets embed.FS

type asset struct {
	name   string
	sha256 string
}

var assets = map[string]asset{
	"linux/amd64":  {name: "kopia-0.23.1-linux-amd64.gz", sha256: "e306c3d48b47756912928738241baffe68d1a8a16ab804ab3fbabd725a61df7f"},
	"linux/arm64":  {name: "kopia-0.23.1-linux-arm64.gz", sha256: "7986754bdc38d8bbb1d03368c22f7a499171f3f0bec86b834a8153fb1b58ab06"},
	"darwin/amd64": {name: "kopia-0.23.1-darwin-amd64.gz", sha256: "a08fc573fe244d06a3f11dccf2e95f2837fbc1a80fa708197bb6b1a90c7b1ba9"},
	"darwin/arm64": {name: "kopia-0.23.1-darwin-arm64.gz", sha256: "2b73694b6cfc3bd064e4db744aa9e9674dc804997a67405351f43c95a9d274fa"},
}
