//go:build !windows

package main

// Non-Windows targeting platform halves (development and test
// machines). There is no SYSTEM account or session 0 here, so the
// machine context never self-detects: targeting on these platforms
// is switched on only by an explicit config targetUser, and the
// console user is never discovered. The headless.profiles
// override order then decides the default target, which is what
// the tests drive.

func platformMachineContext() (bool, string) { return false, "" }

func platformConsoleUser() string { return "" }
