package main

// The uploaded Host pack references these symbols, but the files
// that define them (partition_live.go, partition_session_auto.go)
// were not in the pack. These shims keep the beta Host buildable.
// They do not change Access Computer, Files, or harvest behaviour
// on the live Host: this beta binary is a side-by-side plant.

import (
	"fmt"
	"net/http"
	"time"
)

const (
	partitionLiveBrowseStall = 2 * time.Second
	partitionLiveBrowseCap   = 8 * time.Second
)

func (a *app) apiPartitionLiveBrowse(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 501, map[string]string{"error": "partition live browse is not in this beta Host pack"})
}

func (a *app) apiPartitionSessionArm(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 501, map[string]string{"error": "partition session arm is not in this beta Host pack"})
}

func (a *app) apiPartitionSessionAuto(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 501, map[string]string{"error": "partition session auto is not in this beta Host pack"})
}

func (a *app) partitionSessionAutoTick(machineID string) {
	_ = machineID
}

func (a *app) partitionCloudArm(machineID string) (bool, error) {
	_ = machineID
	return false, fmt.Errorf("partition cloud arm is not in this beta Host pack")
}

func (a *app) partitionLiveWallpaper(machineID string) (any, error) {
	_ = machineID
	return nil, fmt.Errorf("partition live wallpaper is not in this beta Host pack")
}

type partitionLiveChild struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	MoveID string `json:"moveId"`
}

type iconPosItem struct {
	Name string `json:"name"`
	X    int    `json:"x"`
	Y    int    `json:"y"`
}

func (a *app) partitionLiveDesktopIcons(machineID string) ([]partitionLiveChild, error) {
	_ = machineID
	return nil, fmt.Errorf("partition live desktop icons are not in this beta Host pack")
}

func (a *app) partitionLivePins(machineID string) ([]partitionLiveChild, []partitionLiveChild, error) {
	_ = machineID
	return nil, nil, fmt.Errorf("partition live pins are not in this beta Host pack")
}

func parseItemPosValue(data []byte) ([]iconPosItem, bool) {
	_ = data
	return nil, false
}

func partitionSharedDesktopPath(p string) bool {
	_ = p
	return false
}

func (a *app) partitionMachineOnline(machineID string) bool {
	_ = machineID
	return false
}

func (a *app) partitionFetchPaths(machineID string, paths []string) error {
	_, _ = machineID, paths
	return fmt.Errorf("partition fetch paths is not in this beta Host pack")
}

func (a *app) partitionDocumentMoveID(machineID, path string) string {
	_, _ = machineID, path
	return ""
}
