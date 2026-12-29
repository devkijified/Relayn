package main

import (
	_ "embed"
	"encoding/base64"
)

// iconPNG is the app icon artwork (the orbit clip), embedded so the
// served pages can declare it as their favicon and show it in the
// header band with no external request. It is byte-identical to the
// 256px entry of assets/relayn-mover.ico, the same artwork the
// Windows exes carry as their file icon: the app window, its
// taskbar button and the page header all show one and the same mark.
//
//go:embed icon.png
var iconPNG []byte

// iconDataURI is iconPNG as a data URI, filled into the page
// template at serve time (%%ICON_DATA%%).
var iconDataURI = "data:image/png;base64," + base64.StdEncoding.EncodeToString(iconPNG)
