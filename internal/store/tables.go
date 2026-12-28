package store

// noBackup are the tables a backup leaves out: a check finds their rows
// again, or nobody would miss them.
var noBackup = []string{}
