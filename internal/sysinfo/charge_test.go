package sysinfo

import (
	"strconv"
	"testing"
)

func TestLimitCharge(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, chargeSwitch, "1")
	for _, step := range []struct{ pct, want int }{
		{50, 1}, {79, 1}, {80, 0}, {78, 0}, {76, 0}, {75, 1}, {78, 1}, {100, 0},
	} {
		write(t, dir, "capacity", strconv.Itoa(step.pct))
		if err := limitCharge(dir); err != nil {
			t.Fatal(err)
		}
		if got, _ := readInt(dir + "/" + chargeSwitch); got != step.want {
			t.Errorf("at %d%%: switch = %d, want %d", step.pct, got, step.want)
		}
	}
}

func TestQualcommBattery(t *testing.T) {
	root := t.TempDir()
	bat := "/sys/class/power_supply/battery/"
	write(t, root, bat+"capacity", "78")
	write(t, root, bat+chargeSwitch, "0")
	s := &Sampler{Root: root}
	for raw, want := range map[string]int{"-404784": 404, "151367": -151, "2929": 0} {
		write(t, root, bat+"current_now", raw)
		if b := s.battery(); b.CurrentMA != want || b.Limit != chargeStop {
			t.Errorf("current_now %s: got %d mA, limit %d; want %d mA, limit %d", raw, b.CurrentMA, b.Limit, want, chargeStop)
		}
	}
}
