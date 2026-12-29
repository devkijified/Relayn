package main

// Per-user plant: the second rung of the Host plant ladder.
//
// A bare run of a host-role build first tries the service rung
// (selfplant.go): a process running as SYSTEM or as an elevated
// administrator plants the Relayn service and exits. A run that
// cannot plant the service used to fall back to a temporary
// foreground window and nothing more, so a plain double-click
// by an ordinary user left no guard behind at all once the
// window closed. This rung is what that run does instead: it
// plants the Host inside the user's own profile, where no
// administrator rights are needed and no elevation prompt ever
// appears, registers it to start at every logon, launches the
// planted copy, and exits.
//
// The plant is exactly one file and one registry value. The
// copy is a raw byte copy of the delivered executable: the
// account binding baked into that executable as its config
// overlay rides along untouched inside the copy, so the
// per-user copy enrolls, heartbeats and takes commands under
// the same account as a service-planted Host, and shows up in
// the same Admin Viewer. Nothing is written beside the copy:
// no config file, no sidecar, no launcher script. The state
// folder the engine keeps beside whichever executable runs it
// is the engine's existing behaviour, not a plant artifact.
//
// The honest limits of this rung, stated plainly:
//
//   per-user mode sees only that user's own session. It is not
//   a service, it does not run before logon, and it cannot do
//   the service rung's session work.
//   it starts at logon through the user's own Run key, which
//   is the standard, visible place per-user programs use.
//   it retires the moment the service is planted: a privileged
//   run that plants or finds the service removes the per-user
//   leftovers (promotion), and a per-user copy that starts and
//   finds the service installed removes its own logon entry
//   and exits, because the service owns the machine now.
//
// The bare run decides, in order:
//
//   service installed, this process is the planted copy
//       remove the logon entry (best effort) and retire: exit,
//       the service does the work.
//   service installed, this process is any other copy
//       skip. The service owns the machine.
//   service not installed, process privileged
//       skip. The service plant owns this case, and an
//       elevated process must not register a per-user logon
//       entry under the administrator's own account by
//       accident.
//   service not installed, process is the planted copy
//       run the loop in per-user mode (run mode "user").
//   service not installed, ordinary run
//       plant: copy the executable into the user profile when
//       its bytes differ from what is planted, register the
//       logon entry, launch the planted copy, exit. Any step
//       failing skips the plant with the reason logged, and
//       the caller falls back to the foreground loop exactly
//       as before. Differing bytes are not the whole story,
//       though: a stale delivered file differs from a NEWER
//       planted copy too, and running it must not downgrade
//       the plant, so the stamp rule (buildstamp.go) gates
//       the copy: a planted copy that is the newer build
//       stays in place, and the logon entry and the launch
//       belong to it.
//
// This rung never asks for elevation and never tries to gain
// it: everything it writes is inside the user's own profile
// and the user's own registry hive, which the user already
// owns.
//
// The decision logic is platform-neutral and driven through
// the userPlantProbe / userPlantActions seam, so it is
// unit-tested on Linux with fakes. The Windows implementation
// of the seam lives in userplant_windows.go; off Windows
// handleUserPlant reports "not handled" and the bare host run
// keeps its previous behaviour exactly.

import (
	"log"
)

// userPlantProbe abstracts the platform facts the per-user
// decision needs, so tests can fake them.
type userPlantProbe interface {
	// ServiceInstalled reports whether the Relayn service
	// exists on this machine.
	ServiceInstalled() (bool, error)
	// Privileged reports whether this process may install
	// services (SYSTEM, or an elevated administrator).
	Privileged() bool
	// IsInstalledCopy reports whether this process IS the
	// planted per-user copy (it was launched from the install
	// path inside the user profile).
	IsInstalledCopy() bool
	// InstallNeeded reports whether the planted copy is
	// missing or its bytes differ from this executable, so
	// the plant must copy the executable over.
	InstallNeeded() (bool, error)
	// PlantedOlder reports whether the planted copy is an
	// older build than this executable, by the stamp-then-size
	// rule (buildstamp.go). It is asked only when the bytes
	// differ: a planted copy that is a NEWER build than the
	// launcher is never overwritten by it.
	PlantedOlder() (bool, error)
}

// userPlantActions abstracts the mutations the per-user
// decision may order. Every one of them stays inside the
// user's own profile and registry hive.
type userPlantActions interface {
	// CopySelf copies this executable, byte for byte, to the
	// install path inside the user profile.
	CopySelf() error
	// RegisterLogon writes the logon entry that starts the
	// planted copy at every logon.
	RegisterLogon() error
	// UnregisterLogon removes the logon entry.
	UnregisterLogon() error
	// LaunchInstalled starts the planted copy, detached, and
	// returns without waiting for it.
	LaunchInstalled() error
	// RemoveArtifacts removes the logon entry and the planted
	// files, as far as the running state of the machine lets
	// it. Used when the service rung takes over.
	RemoveArtifacts() error
}

// userPlantOutcome is what decideUserPlant settled on.
type userPlantOutcome int

const (
	// userPlantSkip: this rung does not apply, or a plant
	// step failed; the caller proceeds with whatever it was
	// already doing (the foreground fallback).
	userPlantSkip userPlantOutcome = iota
	// userPlantPlanted: the per-user copy is planted and
	// launched; the caller exits 0 and the copy does the work.
	userPlantPlanted
	// userPlantRetire: this process is the planted per-user
	// copy and the service owns the machine now; the caller
	// exits 0 without running the loop.
	userPlantRetire
	// userPlantRunLoop: this process is the planted per-user
	// copy and no service is planted; the caller runs the
	// headless loop in per-user mode.
	userPlantRunLoop
)

// decideUserPlant makes, logs and returns the per-user
// decision. It touches the actions only in the branches the
// decision table above names, and it never fails the caller:
// every refusal lands on userPlantSkip with the reason logged.
func decideUserPlant(probe userPlantProbe, actions userPlantActions) userPlantOutcome {
	installed, err := probe.ServiceInstalled()
	if err != nil {
		log.Printf("user-plant: cannot tell whether the Relayn service is installed (%v); leaving this run to the usual fallback", err)
		return userPlantSkip
	}
	if installed {
		if !probe.IsInstalledCopy() {
			log.Printf("user-plant: the Relayn service is planted on this machine and does the work; nothing for the per-user rung to do")
			return userPlantSkip
		}
		// The service was planted after this copy was: the
		// copy retires. Removing the logon entry is best
		// effort; the outcome does not change either way,
		// because the entry points at a copy that will keep
		// retiring itself until the entry is gone.
		if err := actions.UnregisterLogon(); err != nil {
			log.Printf("user-plant: the Relayn service is planted on this machine now, so this per-user copy retires; removing its logon entry failed (%v), and it will try again at the next logon", err)
		} else {
			log.Printf("user-plant: the Relayn service is planted on this machine now, so this per-user copy retires; removed its logon entry, the service does the work")
		}
		return userPlantRetire
	}
	if probe.Privileged() {
		log.Printf("user-plant: this process has the rights to plant the service, so the service rung owns this run; no per-user copy is planted")
		return userPlantSkip
	}
	if probe.IsInstalledCopy() {
		log.Printf("user-plant: this is the planted per-user copy starting under its own user; running the engine in per-user mode")
		return userPlantRunLoop
	}
	needed, err := probe.InstallNeeded()
	if err != nil {
		log.Printf("user-plant: cannot tell whether the per-user copy needs planting (%v); leaving this run to the usual fallback", err)
		return userPlantSkip
	}
	if needed {
		// The bytes differing only says the two files are not
		// the same file. When the planted copy is the NEWER
		// build (this run is a stale delivered file), replacing
		// it would downgrade the plant, so the copy is skipped
		// and the registration and launch below work on the
		// planted copy as it stands. When the comparison
		// cannot be read, the bytes rule stands as it was.
		if older, oerr := probe.PlantedOlder(); oerr != nil {
			log.Printf("user-plant: cannot tell whether the planted copy is older than this build (%v); going by the differing bytes alone", oerr)
		} else if !older {
			log.Printf("user-plant: the planted per-user copy is a newer build than this copy, so it stays in place; the logon entry and the launch below belong to it")
			needed = false
		}
	}
	if needed {
		if err := actions.CopySelf(); err != nil {
			log.Printf("user-plant: copying the Host into the user profile failed (%v); leaving this run to the usual fallback", err)
			return userPlantSkip
		}
	}
	if err := actions.RegisterLogon(); err != nil {
		log.Printf("user-plant: writing the per-user logon entry failed (%v); the planted copy is not launched, and nothing starts at logon until this is fixed", err)
		return userPlantSkip
	}
	if err := actions.LaunchInstalled(); err != nil {
		log.Printf("user-plant: the per-user copy is planted under the user profile and will start at the next logon, but launching it now failed (%v)", err)
		return userPlantSkip
	}
	log.Printf("user-plant: planted the Host as a per-user copy under this user's profile; it starts at every logon and does the work until the Relayn service is planted on this machine")
	return userPlantPlanted
}

// cleanupUserPlantArtifacts removes the per-user rung's
// leftovers through the actions seam, best effort, with the
// result logged. The caller decides when it runs (a privileged
// run that just planted or found the service calls it, because
// that is the moment the machine is promoted to the service
// rung). It never fails the caller.
func cleanupUserPlantArtifacts(actions userPlantActions) {
	if err := actions.RemoveArtifacts(); err != nil {
		log.Printf("user-plant: removing the per-user copy's leftovers failed (%v); they do no work now that the service is planted, and a later run can try again", err)
		return
	}
	log.Printf("user-plant: removed any per-user copy leftovers; the planted service does the work")
}
