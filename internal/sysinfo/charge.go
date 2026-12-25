package sysinfo

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"time"
)

// The phone is plugged in around the clock, and holding a battery at 100% ages
// it fast. Pixels have a charge limit in their charger driver, which the
// module's service.sh sets. Qualcomm phones only have an on/off switch, so
// LimitCharge flips it. While charging is off the phone runs from USB power.
const (
	chargeSwitch = "battery_charging_enabled"
	chargeStop   = 80 // stop charging at this percentage...
	chargeStart  = 75 // ...and resume at this one
)

// LimitCharge keeps the battery between chargeStart and chargeStop until ctx is
// done, then turns charging back on. It returns right away on phones without
// the switch.
func LimitCharge(ctx context.Context) {
	dir := "/sys/class/power_supply/battery"
	if _, ok := readInt(filepath.Join(dir, chargeSwitch)); !ok {
		return
	}
	defer func() { _ = os.WriteFile(filepath.Join(dir, chargeSwitch), []byte("1"), 0o644) }()
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		if err := limitCharge(dir); err != nil {
			log.Printf("[battery] charge limit: %v", err)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func limitCharge(dir string) error {
	pct, ok := readInt(filepath.Join(dir, "capacity"))
	on, _ := readInt(filepath.Join(dir, chargeSwitch))
	want := on
	switch {
	case !ok || pct <= chargeStart:
		want = 1
	case pct >= chargeStop:
		want = 0
	}
	if want == on {
		return nil
	}
	return os.WriteFile(filepath.Join(dir, chargeSwitch), []byte{byte('0' + want)}, 0o644)
}
