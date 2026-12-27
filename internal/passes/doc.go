// Package passes owns when and how seadex-scout's passes run: one executor
// over a bounded trigger queue, the timer that feeds it on the configured
// cadence, the deadline the alerts read, and the owner-only
// trigger socket the `poll` subcommand submits to. The daemon is the only
// process that runs a pass.
package passes
