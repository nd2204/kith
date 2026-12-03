package cli

import (
	"time"

	"github.com/nd2204/kith/internal/tui"
)

func init() { joinPoll = 20 * time.Millisecond }

// NewTUIBackend is the TUI's Backend on the computer env describes, as
// `kith` without arguments makes it.
func NewTUIBackend(env Env) tui.Backend {
	env = env.withDefaults()
	env.call = &invocation{info: BuildInfo{Version: "dev"}}
	return newTUIBackend(env)
}
