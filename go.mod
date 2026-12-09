module github.com/benwiebe/udb-core

go 1.26.1

require github.com/tfk1410/go-rpi-rgb-led-matrix v0.0.0-20210404121211-ed43f29cbccb

require (
	github.com/benwiebe/udb-plugin-library v0.15.0
	github.com/benwiebe/udb-plugin-samples v0.7.0
	github.com/benwiebe/udb-plugin-temporal v1.5.0
	golang.org/x/image v0.42.0
	golang.org/x/sys v0.43.0
)

require (
	dmitri.shuralyov.com/gpu/mtl v0.0.0-20221208032759-85de2813cf6b // indirect
	github.com/emersion/go-ical v0.0.0-20250609112844-439c63cef608 // indirect
	github.com/emersion/go-webdav v0.7.0 // indirect
	github.com/go-gl/glfw/v3.3/glfw v0.0.0-20250301202403-da16c1255728 // indirect
	github.com/golang/freetype v0.0.0-20170609003504-e2365dfdc4a0 // indirect
	github.com/jezek/xgb v1.1.1 // indirect
	github.com/mattn/go-runewidth v0.0.9 // indirect
	github.com/nsf/termbox-go v1.1.0 // indirect
	github.com/teambition/rrule-go v1.8.2 // indirect
	golang.org/x/exp/shiny v0.0.0-20260410095643-746e56fc9e2f // indirect
	golang.org/x/mobile v0.0.0-20260312152759-81488f6aeb60 // indirect
	golang.org/x/text v0.38.0 // indirect
)

// The matrix library depends on an x/exp version that still contains shiny.
// Use a post-split version to avoid conflicting with the shiny module.
replace golang.org/x/exp v0.0.0-20210220032938-85be41e4509f => golang.org/x/exp v0.0.0-20251017212417-90e834f514db
