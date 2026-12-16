package sysinfo

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, root, p, s string) {
	t.Helper()
	p = filepath.Join(root, p)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRead(t *testing.T) {
	root := t.TempDir()
	bat := "/sys/class/power_supply/battery/"
	write(t, root, bat+"capacity", "81")
	write(t, root, bat+"status", "Not charging")
	write(t, root, bat+"temp", "306")
	write(t, root, bat+"current_now", "-69687")
	write(t, root, bat+"charge_full", "3670000")
	write(t, root, bat+"charge_full_design", "4450000")
	write(t, root, "/sys/devices/platform/google,charger/charge_stop_level", "80")
	write(t, root, "/sys/class/thermal/thermal_zone0/type", "BIG")
	write(t, root, "/sys/class/thermal/thermal_zone0/temp", "47000")
	write(t, root, "/sys/class/thermal/thermal_zone1/type", "LITTLE")
	write(t, root, "/sys/class/thermal/thermal_zone1/temp", "50000")
	write(t, root, "/sys/class/thermal/thermal_zone2/type", "battery") // not a CPU zone
	write(t, root, "/sys/class/thermal/thermal_zone2/temp", "90000")
	write(t, root, "/proc/loadavg", "5.51 4.68 3.17 3/1200 4425")
	write(t, root, "/proc/meminfo", "MemTotal:        5723472 kB\nMemFree:  1 kB\nMemAvailable:    3131076 kB")
	stat := func(user, idle string) {
		write(t, root, "/proc/stat", "cpu  "+user+" 0 0 "+idle+" 0 0 0 0 0 0\ncpu0 1 0 0 1 0 0 0 0 0 0\ncpu1 1 0 0 1 0 0 0 0 0 0\nintr 1")
	}

	s := &Sampler{Root: root, DataPath: root}
	stat("100", "300")
	first := s.Read()
	if first.CPU == nil || first.CPU.UsagePct != 0 {
		t.Fatalf("first sample should have no usage yet: %+v", first.CPU)
	}
	stat("130", "370") // +30 busy, +70 idle
	in := s.Read()

	b := in.Battery
	if b == nil || b.Percent != 81 || b.Status != "Not charging" || b.TempC != 30.6 || b.CurrentMA != -69 || b.Limit != 80 || b.HealthPct != 82 {
		t.Errorf("battery = %+v", b)
	}
	c := in.CPU
	if c.UsagePct != 30 || c.Cores != 2 || c.Load1 != 5.51 || c.TempC != 50 {
		t.Errorf("cpu = %+v", c)
	}
	if m := in.Memory; m == nil || m.TotalBytes != 5723472*1024 || m.UsedBytes != (5723472-3131076)*1024 {
		t.Errorf("memory = %+v", m)
	}
	if st := in.Storage; st == nil || st.TotalBytes == 0 || st.UsedBytes > st.TotalBytes {
		t.Errorf("storage = %+v", st)
	}
}

func TestMissingIsOmitted(t *testing.T) {
	in := (&Sampler{Root: t.TempDir()}).Read()
	if in.Battery != nil || in.CPU != nil || in.Memory != nil || in.Storage != nil {
		t.Errorf("expected empty info, got %+v", in)
	}
}
