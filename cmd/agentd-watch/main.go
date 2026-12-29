// Command agentd-watch is the watch service of agentd: it reads sources by
// software (commands, streams, HTTP, Prometheus, webhooks, Lua, extensions,
// agentd's own sessions) and leaves a message in an agent's mailbox when one of
// its subscriptions matches, so agents do not poll. Agents and humans use it
// through `agentd watch`.
//
//	agentd-watch serve [--socket PATH] [--state DIR] [--log-level info]
//	agentd-watch exts
//	agentd-watch build --with MODULE[@VERSION][=DIR] [-o FILE]
//	agentd-watch version
package main

import (
	_ "github.com/digiogithub/agentd/watchext/all" // the official extensions
	"github.com/digiogithub/agentd/watchext/watchmain"
)

func main() { watchmain.Main() }
