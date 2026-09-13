package worker

import "time"

// SetTickDeadline lets the external tests shorten the bound they assert on.
// It returns the function that puts the old value back.
func SetTickDeadline(d time.Duration) func() {
	old := tickDeadline
	tickDeadline = d
	return func() { tickDeadline = old }
}
