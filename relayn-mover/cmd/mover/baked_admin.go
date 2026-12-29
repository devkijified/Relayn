//go:build adminbuild

package main

import "relayn-mover/internal/config"

// The packaged Admin build is compiled with -tags adminbuild. Its
// role and features are therefore defaults of the executable itself;
// this exe's own sidecar (relayn-mover-admin.config.json, or a
// legacy config.json) can still override them at runtime, but a
// sidecar written for the Mover role is ignored: see the role
// guard in loadStartupConfig.
func init() {
	config.SetBuildDefaults("admin", config.Features{
		Move: false, Inbox: true, Import: true,
	})
}
