package runtime

import (
	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/systheme"
	"github.com/YoanWai/agent-manager/internal/ui/effects"
	"maps"
)

type Services struct{}
type ProbeRequest struct {
	Target uint64
	CLIs   map[string]config.CLI
}
type ProbeResult struct {
	Installed map[string]bool
	Scheme    systheme.Scheme
}

func (ProbeRequest) EffectName() string            { return "onboarding-probe" }
func (r ProbeRequest) EffectCopy() effects.Request { r.CLIs = maps.Clone(r.CLIs); return r }
func (ProbeResult) EffectResult()                  {}
func (r ProbeRequest) Run(Services) (effects.Result, error) {
	installed := make(map[string]bool, len(r.CLIs))
	for name, cli := range r.CLIs {
		installed[name] = cli.CheckInstalled(cli.Command) == nil
	}
	return ProbeResult{Installed: installed, Scheme: systheme.DetectOS()}, nil
}
