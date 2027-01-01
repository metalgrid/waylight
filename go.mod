module github.com/metalgrid/waylight

go 1.27.5

require (
	github.com/godbus/dbus/v5 v5.2.4
	github.com/metalgrid/weld v0.100.1-0.20270101162037-22318fadd49c
	golang.org/x/sys v0.51.0
)

require (
	github.com/clipperhouse/uax29/v2 v2.7.0 // indirect
	github.com/ebitengine/purego v0.8.3 // indirect
	github.com/jupiterrider/purego-sdl3 v0.0.0-20260514083405-8523da70a041 // indirect
	github.com/tdewolff/parse/v2 v2.25.0 // indirect
	golang.org/x/image v0.49.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)

ignore (
	./packaging/pkg
	./packaging/src
	./target
	./vm
)
