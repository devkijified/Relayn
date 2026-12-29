//go:build moverbuild

package main

import "relayn-mover/internal/config"

// The packaged Mover build is compiled with -tags moverbuild. Its
// role and features are therefore defaults of the executable itself;
// this exe's own sidecar (relayn-mover.config.json, or a legacy
// config.json) can still override them at runtime, but a sidecar
// written for the Admin role is ignored: see the role guard in
// loadStartupConfig.
func init() {
	config.SetBuildDefaults("mover", config.Features{
		Move: true, Inbox: false, Import: false,
	})
}
