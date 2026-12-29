//go:build !windows

package main

import (
	"strings"
	"testing"
)

// TestFilesWaitNamedOutcomes guards the Files-door wait stall fix:
// Viewer used to park on viewerWaiting (and throw that same string on
// timeout), so a dead push looked like endless waiting. Files waits
// must use fWait with a named timeout, refuse an empty command id, and
// bound the local download status poll. Desk/view keep vWait.
func TestFilesWaitNamedOutcomes(t *testing.T) {
	ui := readSource(t, "ui.go")

	for _, want := range []string{
		"async function fWait(",
		"fmt('viewerTimedOut')",
		"fmt('filesNoCommandId')",
		"filesDownloadTimedOut",
		"filesUploadWaiting",
		"filesCopyFrom",
		"filesCopyTo",
		"explorer-table",
		"filesColName",
		"filesColModified",
		"filesColType",
		"filesColSize",
		"ffback",
		"ffup",
		"ffpath",
		"navigateFiles",
		"ffsidebar",
		"ffforward",
		"filesHome",
		"filesQuickAccess",
		"fx-app",
		"filesGoForward",
		"renderFilesHome",
		"filesItemContextMenu",
		"filesEmptyContextMenu",
		"filesCopyPath",
		"filesProperties",
		"filesCtxOpen",
		"oncontextmenu",
	} {
		if !strings.Contains(ui, want) {
			t.Errorf("ui.go lost Files wait/Explorer marker %q", want)
		}
	}

	filesStart := strings.Index(ui, "// ---------- the Viewer build: Files door ----------")
	if filesStart < 0 {
		t.Fatal("Files door section marker missing in ui.go")
	}
	filesEnd := strings.Index(ui[filesStart:], "/* ---------- THE PARTITION door ---------- */")
	if filesEnd < 0 {
		t.Fatal("Partition door section marker after Files door missing in ui.go")
	}
	filesBlock := ui[filesStart : filesStart+filesEnd]
	if strings.Contains(filesBlock, "fmt('viewerWaiting')") {
		t.Error("Files door must not use viewerWaiting for status or timeout; use named progress and viewerTimedOut")
	}
	if !strings.Contains(filesBlock, "fWait(") {
		t.Error("Files door must wait through fWait")
	}
	if strings.Contains(filesBlock, "vWait(") {
		t.Error("Files door must not call vWait; desk/view keep vWait, Files uses fWait")
	}
	if !strings.Contains(filesBlock, "dlEnd") || !strings.Contains(filesBlock, "filesDownloadTimedOut") {
		t.Error("Files download status poll must time out with a named outcome")
	}

	if !strings.Contains(filesBlock, "ffsidebar") || !strings.Contains(filesBlock, "FX_HOME") {
		t.Error("Files door must ship left nav + Home place (Win11 Explorer replica)")
	}
	if !strings.Contains(filesBlock, "filesGoForward") || !strings.Contains(ui, `id="ffforward"`) {
		t.Error("Files door must offer Forward like Explorer")
	}
	if !strings.Contains(filesBlock, "Backspace") || !strings.Contains(filesBlock, "filesGoUp") {
		t.Error("Files door must wire Backspace to go up")
	}
	for _, dash := range []string{"\u2014", "\u2013"} {
		if strings.Contains(filesBlock, dash) {
			t.Error("Files door must not contain em or en dashes")
		}
	}

	viewer := readSource(t, "viewer.go")
	if !strings.Contains(viewer, "files-push queued without a command id") {
		t.Error("apiFilesUpload must refuse an empty commandId with a named error")
	}
}
