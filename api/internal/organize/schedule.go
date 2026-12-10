package organize

import (
	"fmt"
	"slices"
)

// A missing selection is the pre-selection default. An explicitly empty list disables both drives.
type Drives []string

func (d Drives) Selected(drive string) bool { return d == nil || slices.Contains(d, drive) }
func (d Drives) Validate() error {
	seen := map[string]bool{}
	for _, drive := range d {
		if (drive != "115" && drive != "quark") || seen[drive] {
			return fmt.Errorf("网盘选项无效")
		}
		seen[drive] = true
	}
	return nil
}

type Schedule struct {
	Cron   string `json:"cron"`
	Drives Drives `json:"drives"`
}
