package app

import (
	"fmt"
)

func (a *App) printDashboardURLs() {
	d := a.dashboard
	local, origin, addr, pending := d.LocalURL(), d.Origin(), d.AddressURL(), d.PendingBindAddr()
	printed := map[string]bool{}
	line := func(url, note string) {
		if url == "" || printed[url] {
			return
		}
		printed[url] = true
		if len(printed) == 1 {
			fmt.Printf("Dashboard: %s  (%s)\n", url, note)
			return
		}
		fmt.Printf("           %s  (%s)\n", url, note)
	}
	line(local, "this machine")
	if pending != "" {
		fmt.Printf("           %s  (waiting for this address to appear; will bind automatically)\n", pending)
		return
	}
	line(origin, "any device")
	line(addr, "by address; the browser warns — this machine's own certificate")
}
