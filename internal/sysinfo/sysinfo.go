// Package sysinfo reads phone health (battery, CPU, memory, storage) from
// /sys and /proc for the status bar. Every field is best-effort: anything the
// kernel doesn't expose is left out.
package sysinfo

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

type Battery struct {
	Percent   int     `json:"percent"`
	Status    string  `json:"status"`              // Charging, Discharging, Not charging, Full
	TempC     float64 `json:"tempC"`               // battery temperature
	CurrentMA int     `json:"currentMA"`           // positive = charging
	Limit     int     `json:"limit,omitempty"`     // charge stop level, if set below 100
	HealthPct int     `json:"healthPct,omitempty"` // full capacity vs design capacity
}

type CPU struct {
	UsagePct float64 `json:"usagePct"` // all cores, since the previous sample
	Load1    float64 `json:"load1"`
	Cores    int     `json:"cores"`
	TempC    float64 `json:"tempC,omitempty"` // hottest CPU cluster
}

type Usage struct {
	UsedBytes  uint64 `json:"usedBytes"`
	TotalBytes uint64 `json:"totalBytes"`
}

type Info struct {
	Battery *Battery `json:"battery,omitempty"`
	CPU     *CPU     `json:"cpu,omitempty"`
	Memory  *Usage   `json:"memory,omitempty"`
	Storage *Usage   `json:"storage,omitempty"`
}

// Sampler computes CPU usage as the delta between successive Read calls.
type Sampler struct {
	Root     string // filesystem root, "" for "/" (tests point it elsewhere)
	DataPath string // filesystem to report storage for

	mu              sync.Mutex
	lastIdle, lastT uint64
}

func New() *Sampler { return &Sampler{DataPath: "/data"} }

func (s *Sampler) path(p string) string { return filepath.Join("/", s.Root, p) }

func (s *Sampler) Read() Info {
	var in Info
	in.Battery = s.battery()
	in.CPU = s.cpu()
	in.Memory = s.memory()
	if s.DataPath != "" {
		var st syscall.Statfs_t
		if syscall.Statfs(s.DataPath, &st) == nil {
			total := st.Blocks * uint64(st.Bsize)
			in.Storage = &Usage{TotalBytes: total, UsedBytes: total - st.Bavail*uint64(st.Bsize)}
		}
	}
	return in
}

func (s *Sampler) battery() *Battery {
	dir := s.path("/sys/class/power_supply/battery")
	pct, ok := readInt(dir + "/capacity")
	if !ok {
		return nil
	}
	b := &Battery{Percent: pct, Status: readStr(dir + "/status")}
	_, qualcomm := readInt(dir + "/" + chargeSwitch)
	if t, ok := readInt(dir + "/temp"); ok {
		b.TempC = float64(t) / 10
	}
	if c, ok := readInt(dir + "/current_now"); ok {
		b.CurrentMA = c / 1000
		if qualcomm {
			// Qualcomm reports discharging as positive, and a few mA of
			// noise while charging is paused.
			b.CurrentMA = -b.CurrentMA
			if b.CurrentMA > -10 && b.CurrentMA < 10 {
				b.CurrentMA = 0
			}
		}
	}
	if lim, ok := readInt(s.path("/sys/devices/platform/google,charger/charge_stop_level")); ok && lim > 0 && lim < 100 {
		b.Limit = lim
	} else if qualcomm {
		b.Limit = chargeStop
	}
	full, ok1 := readInt(dir + "/charge_full")
	design, ok2 := readInt(dir + "/charge_full_design")
	if ok1 && ok2 && design > 0 {
		b.HealthPct = full * 100 / design
	}
	return b
}

func (s *Sampler) cpu() *CPU {
	f, err := os.Open(s.path("/proc/stat"))
	if err != nil {
		return nil
	}
	defer f.Close()
	c := &CPU{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 5 || !strings.HasPrefix(fields[0], "cpu") {
			continue
		}
		if fields[0] != "cpu" {
			c.Cores++
			continue
		}
		var total, idle uint64
		for i, v := range fields[1:] {
			n, _ := strconv.ParseUint(v, 10, 64)
			total += n
			if i == 3 || i == 4 { // idle, iowait
				idle += n
			}
		}
		s.mu.Lock()
		if s.lastT > 0 && total > s.lastT {
			dt, di := total-s.lastT, idle-s.lastIdle
			c.UsagePct = float64(dt-di) * 100 / float64(dt)
		}
		s.lastT, s.lastIdle = total, idle
		s.mu.Unlock()
	}
	if la := strings.Fields(readStr(s.path("/proc/loadavg"))); len(la) > 0 {
		c.Load1, _ = strconv.ParseFloat(la[0], 64)
	}
	c.TempC = s.cpuTemp()
	return c
}

// cpuTemp returns the hottest CPU thermal zone. Pixel (Tensor) names them
// BIG/MID/LITTLE; other devices use names containing "cpu".
func (s *Sampler) cpuTemp() float64 {
	zones, _ := filepath.Glob(s.path("/sys/class/thermal/thermal_zone*"))
	max := 0
	for _, z := range zones {
		typ := strings.ToLower(readStr(z + "/type"))
		if typ != "big" && typ != "mid" && typ != "little" && !strings.Contains(typ, "cpu") {
			continue
		}
		if t, ok := readInt(z + "/temp"); ok && t > max {
			max = t
		}
	}
	return float64(max) / 1000
}

func (s *Sampler) memory() *Usage {
	f, err := os.Open(s.path("/proc/meminfo"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var total, avail uint64
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		n, _ := strconv.ParseUint(fields[1], 10, 64)
		switch fields[0] {
		case "MemTotal:":
			total = n * 1024
		case "MemAvailable:":
			avail = n * 1024
		}
	}
	if total == 0 {
		return nil
	}
	return &Usage{TotalBytes: total, UsedBytes: total - avail}
}

func readStr(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func readInt(p string) (int, bool) {
	n, err := strconv.Atoi(readStr(p))
	return n, err == nil
}
