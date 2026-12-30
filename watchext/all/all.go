// Package all registers the official agentd-watch extensions.
package all

import (
	_ "github.com/digiogithub/agentd/watchext/discord"
	_ "github.com/digiogithub/agentd/watchext/gmail"
	_ "github.com/digiogithub/agentd/watchext/googlechat"
	_ "github.com/digiogithub/agentd/watchext/imap"
	_ "github.com/digiogithub/agentd/watchext/outlook"
	_ "github.com/digiogithub/agentd/watchext/slack"
	_ "github.com/digiogithub/agentd/watchext/teams"
	_ "github.com/digiogithub/agentd/watchext/telegram"
	_ "github.com/digiogithub/agentd/watchext/whatsapp"
)
