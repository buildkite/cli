package agent

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/buildkite/cli/v3/internal/config"
	bkErrors "github.com/buildkite/cli/v3/internal/errors"
)

const agentArgHint = "Pass an agent ID, ORGANIZATION_SLUG/AGENT_ID, or an agent URL such as https://buildkite.com/organizations/ORGANIZATION_SLUG/agents/AGENT_ID"

func parseAgentArg(agent string, conf *config.Config) (string, string, error) {
	var org, id string
	agentIsURL := strings.Contains(agent, ":")
	agentIsSlug := !agentIsURL && strings.Contains(agent, "/")

	if agentIsURL {
		parsed, err := url.Parse(agent)
		if err != nil {
			return "", "", bkErrors.NewValidationError(err, fmt.Sprintf("invalid agent URL %q", agent), agentArgHint)
		}
		part := strings.Split(parsed.Path, "/")
		if len(part) < 4 {
			return "", "", bkErrors.NewValidationError(nil, fmt.Sprintf("agent URL %q does not name an organization and an agent", agent), agentArgHint)
		}
		org = part[2]
		if part[3] == "agents" {
			if len(part) < 5 {
				return "", "", bkErrors.NewValidationError(nil, fmt.Sprintf("agent URL %q does not name an agent", agent), agentArgHint)
			}
			id = part[4]
		} else {
			id = part[len(part)-1]
		}
	} else if agentIsSlug {
		part := strings.Split(agent, "/")
		org, id = part[0], part[1]
	} else {
		org = conf.OrganizationSlug()
		id = agent
	}

	if org == "" || id == "" {
		return "", "", bkErrors.NewValidationError(nil, fmt.Sprintf("agent argument %q does not name an organization and an agent", agent), agentArgHint)
	}

	return org, id, nil
}
