package actions

import (
	"errors"
	"fmt"
	"regexp"
)

// ServiceParams target one service adapter (and optionally one object in it).
// These rules mirror the agent's own validation; both sides enforce them.
type ServiceParams struct {
	Service string `json:"service"`
	Target  string `json:"target,omitempty"`
}

var (
	containerIDRe = regexp.MustCompile(`^[a-f0-9]{12,64}$`)
	modelNameRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,199}$`)
)

func ValidateServiceParams(actionID string, p ServiceParams) error {
	switch actionID {
	case "service_start", "service_stop", "service_restart":
		switch p.Service {
		case "ollama":
			if p.Target != "" {
				return errors.New("ollama lifecycle actions take no target")
			}
		case "docker":
			if !containerIDRe.MatchString(p.Target) {
				return errors.New("docker actions require a container ID")
			}
		default:
			return fmt.Errorf("service %q has no lifecycle control (it is read-only)", p.Service)
		}
	case "model_unload":
		if p.Service != "ollama" {
			return errors.New("model_unload applies only to ollama")
		}
		if !modelNameRe.MatchString(p.Target) {
			return errors.New("invalid model name")
		}
	default:
		return fmt.Errorf("%q is not a service action", actionID)
	}
	return nil
}
