//go:build hostbuild

package main

import "relayn-mover/internal/config"

// The side-by-side BETA Host is compiled with -tags hostbuild.
// A raw ./cmd/mover build has no baked role, so Defaults() boots
// as the Mover ("Move this laptop, keep everything"). This init
// bakes role=host so a double-click never opens that Mover UI.
func init() {
	config.SetBuildDefaults("host", config.Features{
		Move: false, Inbox: false, Import: false,
	})
}

// betaHostBuild marks this binary as the side-by-side BETA Host.
// Bare runs and live plant flags must stay on the HostBeta path
// and must never plant or replace %ProgramData%\Relayn\Host.
const betaHostBuild = true
