// Package netem translates validated scenario settings into iproute2 arguments.
package netem

import "strconv"

func percent(v float64) string {
	return strconv.FormatFloat(v, 'f', 8, 64) + "%"
}

// Loss targets the long-run loss fraction and mean dropped run length.
// NetEm's random loss correlation smooths its random draw. It can drive
// the observed loss almost to zero even when the target is several percent.
func Loss(loss float64, burst int) []string {
	if loss <= 0 || loss >= 100 || burst <= 1 {
		// Explicit zero correlation also resets an existing random qdisc.
		return []string{"loss", "random", percent(loss), percent(0)}
	}
	// Good sends every packet, bad drops every packet. For transition
	// probabilities p and r, loss = p/(p+r) and mean bad run = 1/r.
	// Above burst/(burst+1) loss, preserve the requested loss and use
	// the shortest feasible mean burst (one good packet between runs).
	r := min(100/float64(burst), 100*(100-loss)/loss)
	p := min(100, r*loss/(100-loss))
	return []string{"loss", "gemodel", percent(p), percent(r), "100%", "0%"}
}
