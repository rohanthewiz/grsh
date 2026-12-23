module github.com/rohanthewiz/grsh

go 1.26.1

require (
	github.com/chzyer/readline v1.5.1
	// A commit, not a tag: v1.3.0 drops keys typed while its cursor probe is
	// being answered (N-082), and the fix is merged upstream but not released.
	// Any tag after v1.3.0 cut from master can replace it.
	github.com/reeflective/readline v1.3.1-0.20260930123206-60a4fa9ff0ac
	github.com/rohanthewiz/bytdb v0.11.0
	github.com/rohanthewiz/logger v1.3.0
	github.com/rohanthewiz/rweb v0.1.28
	github.com/rohanthewiz/serr v1.4.0
	golang.org/x/sys v0.46.0
	golang.org/x/term v0.44.0
)

require (
	github.com/rivo/uniseg v0.4.7 // indirect
	github.com/rohanthewiz/btypedb v0.7.0 // indirect
	github.com/rohanthewiz/element v0.5.6 // indirect
	github.com/sirupsen/logrus v1.9.4 // indirect
	github.com/tidwall/btype v0.3.0 // indirect
)
