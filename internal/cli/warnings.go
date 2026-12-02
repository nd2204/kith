package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/nd2204/kith/internal/project"
)

// The checks here are what needs someone in a Project as a whole (PRD
// 15.3). The TUI shows them over the secrets; `kith doctor` reports them.

// soleAdmin returns the one Machine of an Admin Member of st, when there is
// exactly one: losing it leaves nobody to grant, revoke or approve a join.
func soleAdmin(st *project.State) (project.Machine, bool) {
	var admins []project.Machine
	for _, m := range st.Machines {
		if st.IsAdmin(m.Key) {
			admins = append(admins, m)
		}
	}
	if len(admins) != 1 {
		return project.Machine{}, false
	}
	return admins[0], true
}

// singleCopies returns, for each Config of st not archived that exactly one
// Machine may read, that Machine: losing it loses the Config's values.
func singleCopies(st *project.State) map[string]project.Machine {
	out := map[string]project.Machine{}
	for _, c := range orderedConfigs(st) {
		if c.Archived() || st.Archived() {
			continue
		}
		var holders []project.Machine
		for _, m := range st.Machines {
			if st.CanRead(c.ID, m.Key) {
				holders = append(holders, m)
			}
		}
		if len(holders) == 1 {
			out[c.Name] = holders[0]
		}
	}
	return out
}

// projectWarnings says what needs someone in st, one line each. agent is
// the error asking the Agent of this computer for its status, nil when it
// answered.
func projectWarnings(st *project.State, agent error) []string {
	var out []string
	if m, ok := soleAdmin(st); ok && len(st.Machines) > 0 {
		out = append(out, fmt.Sprintf("only one Admin machine (%s): add another before it is lost", m.Name))
	}
	byMachine := map[string][]string{}
	var machines []string
	single := singleCopies(st)
	for _, c := range orderedConfigs(st) {
		m, ok := single[c.Name]
		if !ok {
			continue
		}
		if byMachine[m.Name] == nil {
			machines = append(machines, m.Name)
		}
		byMachine[m.Name] = append(byMachine[m.Name], c.Name)
	}
	for _, m := range machines {
		cfgs := byMachine[m]
		out = append(out, fmt.Sprintf("%s %s only on %s: grant %s to another machine",
			plural(len(cfgs), "config", "configs"), strings.Join(cfgs, ", "), m, plural(len(cfgs), "it", "them")))
	}
	if agent != nil {
		out = append(out, "the Agent is not running on this computer; start it with `kith agent install`")
	}
	return out
}

// agentCheckTimeout bounds asking the Agent whether it runs, for a screen
// that asks every few seconds.
const agentCheckTimeout = time.Second

// agentDown asks this computer's Agent for its status; nil when it answers.
func (env Env) agentDown() error {
	c, err := env.agentClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), agentCheckTimeout)
	defer cancel()
	_, err = c.Status(ctx)
	return err
}
