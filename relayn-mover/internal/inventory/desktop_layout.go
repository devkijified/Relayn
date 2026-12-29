package inventory

// DesktopLayoutItems is present on the live Host inventory. The
// uploaded Host pack calls it, but the matching inventory file was
// not in that pack. The beta Host build returns no layout items
// rather than inventing icon positions.
func DesktopLayoutItems(p Profile) []Item {
	_ = p
	return nil
}
