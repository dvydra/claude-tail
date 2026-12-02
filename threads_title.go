package main

import (
	"fmt"
	"io"
	"strings"
)

// `entire-tail threads title <title>` names the TAB this session runs in (not
// the pane). The reassess prompt and the /thread-title skill call it, so the
// script has one fixed home: this binary. Outside the terminal it does nothing
// and exits 0, so an agent can run it anywhere.

func threadsTitle(args []string, getenv func(string) string, errOut io.Writer) int {
	title := strings.TrimSpace(strings.Join(args, " "))
	if title == "" {
		return threadsUsage(errOut, "title <title>")
	}
	pane := ownPaneID(getenv)
	if pane == "" {
		return 0
	}
	if err := terminal.SetTabTitle(pane, title); err != nil {
		fmt.Fprintln(errOut, "entire-tail threads title: "+err.Error())
		return threadsExitMiss
	}
	return 0
}
