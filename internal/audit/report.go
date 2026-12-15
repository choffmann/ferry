package audit

import (
	"fmt"
	"io"
	"sort"
	"strings"
)

const detailIndent = "           "

var statusColor = map[Status]string{
	OK:     "\x1b[32m",
	Warn:   "\x1b[33m",
	Fail:   "\x1b[31m",
	Skip:   "\x1b[90m",
	Manual: "\x1b[90m",
	Info:   "\x1b[90m",
}

func render(out io.Writer, header string, results []Result, color bool) {
	results = append([]Result(nil), results...)
	sort.SliceStable(results, func(i, j int) bool { return results[i].Block < results[j].Block })
	fmt.Fprintln(out, header)
	counts := map[Status]int{}
	var current Block = -1
	for _, r := range results {
		if r.Block != current {
			current = r.Block
			fmt.Fprintf(out, "\n%s\n", r.Block.Title())
		}
		tag := fmt.Sprintf("%-9s", "["+r.Status.String()+"]")
		if color {
			tag = statusColor[r.Status] + tag + "\x1b[0m"
		}
		fmt.Fprintf(out, "  %s%s\n", tag, r.Title)
		if r.Detail != "" && (r.Status == Warn || r.Status == Fail || r.Status == Skip) {
			for _, line := range strings.Split(r.Detail, "\n") {
				fmt.Fprintf(out, "%s%s\n", detailIndent, line)
			}
		}
		counts[r.Status]++
	}
	var parts []string
	for _, s := range []Status{OK, Warn, Fail, Skip, Manual} {
		parts = append(parts, fmt.Sprintf("%d %s", counts[s], s))
	}
	fmt.Fprintf(out, "\n%s\n", strings.Join(parts, " · "))
}
