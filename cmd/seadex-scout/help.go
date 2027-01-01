package main

import (
	"fmt"
	"io"
	"strings"
)

const (
	modeHelp    = "help"
	modeVersion = "version"
)

// commands is what help lists. The word daemon does what no word does, and is not in it.
var commands = []struct{ name, takes, help string }{
	{help: "starts seadex-scout, which runs until somebody stops it. The container does this."},
	{modePoll, "[--full | --reevaluate]", "asks the running seadex-scout for a quick check and waits for its end. " +
		"--full asks for a full check, and --reevaluate for one that judges again what is stored and asks no other service. " +
		"The exit code is 0 when the check succeeded and 1 when it failed."},
	{modeHealth, "", "ends with 0 when the running seadex-scout is healthy and with 1 when it is not. The health check of the container runs it."},
	{modeAdmin, "<command>", "changes the accounts, keys and certificates of the running seadex-scout. \"help admin\" lists the commands."},
	{modeStore, "<command>", "checks the store, backs it up and brings a backup back. \"help store\" lists the commands."},
	{modeVersion, "", "prints the version."},
	{modeHelp, "[<command>]", "prints this list, or what one command does."},
}

// told answers help and version on out. They need nothing of the container, so they work also
// where a start fails. ok is false for every other invocation.
func told(args []string, out io.Writer) (ok bool) {
	if len(args) == 1 && args[0] == modeVersion {
		_, _ = fmt.Fprintln(out, buildName())
		return true
	}
	if len(args) == 0 || len(args) > 2 || args[0] != modeHelp {
		return false
	}
	for _, c := range commands {
		if len(args) == 1 || c.name == args[1] {
			_, _ = fmt.Fprintf(out, "%s\n    %s\n", strings.Join(strings.Fields(program+" "+c.name+" "+c.takes), " "), c.help)
			ok = true
		}
	}
	return ok
}

// helpFirst turns "help admin" and "help store" into "admin help" and "store help", since those
// commands list their own.
func helpFirst(args []string) []string {
	if len(args) == 2 && args[0] == modeHelp && (args[1] == modeAdmin || args[1] == modeStore) {
		return []string{args[1], modeHelp}
	}
	return args
}
