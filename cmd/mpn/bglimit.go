package main

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"

	"mpn/internal/background"
	"mpn/internal/installer"
	"mpn/internal/store"
)

// bgPercentKey is the setting that holds the share of the server's memory all background services may use together.
const bgPercentKey = "bg.percent"

// bgPercent is the share in use. runBg sets it from the database before any unit is rendered.
var bgPercent = background.DefaultPercent

// memTotalMB reads the memory of the server. It is a variable so that tests can answer for /proc/meminfo.
var memTotalMB = func() int {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if rest, ok := strings.CutPrefix(sc.Text(), "MemTotal:"); ok {
			fields := strings.Fields(rest)
			if len(fields) > 0 {
				if kb, err := strconv.Atoi(fields[0]); err == nil {
					return kb / 1024
				}
			}
		}
	}
	return 0
}

// bgLoadPercent reads the saved share, or the default when none was chosen.
func bgLoadPercent(st *store.Store) int {
	v, _ := st.Setting(bgPercentKey, "")
	if n, err := strconv.Atoi(v); err == nil && background.ValidSlicePercent(n) == nil {
		return n
	}
	return background.DefaultPercent
}

// bgDefaultLimitMB is the limit of a service without its own: a quarter of the slice, or 0 when the memory is not known.
func bgDefaultLimitMB() int {
	total := memTotalMB()
	if total < 1 {
		return 0
	}
	return background.DefaultMemoryMB(background.SliceMB(total, bgPercent))
}

// bgSliceAction writes the unit of the slice that holds every background service.
func bgSliceAction() (installer.Action, bool) {
	content, err := background.Slice(memTotalMB(), bgPercent)
	if err != nil {
		return installer.Action{}, false
	}
	return installer.WriteFile(background.SliceFile, content, 0o644), true
}

// bgLimit shows or changes the share of the server's memory that all background services may use together.
func bgLimit(st *store.Store, percent int, apply bool) {
	total := memTotalMB()
	cur := bgLoadPercent(st)
	if percent == 0 {
		if total < 1 {
			fmt.Printf("background services together: %d%% of the server's memory\n", cur)
			return
		}
		mb := background.SliceMB(total, cur)
		fmt.Printf("background services together: %d%% of %d MB = %d MB; a service without its own limit gets %d MB\n", cur, total, mb, background.DefaultMemoryMB(mb))
		return
	}
	fail(background.ValidSlicePercent(percent))
	bgPercent = percent
	if !apply {
		fmt.Printf("# checked only. With -apply the services of every site would share %d%% of the memory\n", percent)
		return
	}
	requireLinuxRoot()
	fail(st.SetSetting(bgPercentKey, strconv.Itoa(percent)))
	sites, err := st.ListSites()
	fail(err)
	plan, _, err := bgSyncPlan(st, sites, background.UnitDir)
	fail(err)
	fail(runPlanQuiet(plan))
	fmt.Printf("background services together may use %d%% of the memory\n", percent)
}
