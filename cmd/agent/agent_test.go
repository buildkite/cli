package agent

import (
	"testing"

	"github.com/buildkite/cli/v3/internal/config"
	"github.com/spf13/afero"
)

func TestParseAgentArgRejectsIncompleteURLs(t *testing.T) {
	t.Parallel()

	testcases := map[string]string{
		"organization URL":        "https://buildkite.com/buildkite",
		"agents URL without ID":   "https://buildkite.com/organizations/buildkite/agents",
		"agents URL trailing sep": "https://buildkite.com/organizations/buildkite/agents/",
		"empty slug":              "buildkite/",
	}

	for name, input := range testcases {
		input := input
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			conf := config.New(afero.NewMemMapFs(), nil)
			conf.SelectOrganization("testing", true)

			if _, _, err := parseAgentArg(input, conf); err == nil {
				t.Errorf("expected an error for %q, got none", input)
			}
		})
	}
}

func TestParseAgentArg(t *testing.T) {
	t.Parallel()

	testcases := map[string]struct {
		url, org, agent string
	}{
		"slug": {
			url:   "buildkite/abcd",
			org:   "buildkite",
			agent: "abcd",
		},
		"id": {
			url:   "abcd",
			org:   "testing",
			agent: "abcd",
		},
		"url": {
			url:   "https://buildkite.com/organizations/buildkite/agents/018a4a65-bfdb-4841-831a-ff7c1ddbad99",
			org:   "buildkite",
			agent: "018a4a65-bfdb-4841-831a-ff7c1ddbad99",
		},
		"clustered url": {
			url:   "https://buildkite.com/organizations/buildkite/clusters/0b7c9944-10ba-434d-9dbb-b332431252de/queues/3d039cf8-9862-4cb0-82cd-fc5c497a265a/agents/018c3d31-1b4a-454a-87f6-190b206e3759",
			org:   "buildkite",
			agent: "018c3d31-1b4a-454a-87f6-190b206e3759",
		},
	}

	for name, testcase := range testcases {
		testcase := testcase
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			conf := config.New(afero.NewMemMapFs(), nil)
			conf.SelectOrganization("testing", true)
			org, agent, err := parseAgentArg(testcase.url, conf)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if org != testcase.org {
				t.Error("parsed organization slug did not match expected")
			}
			if agent != testcase.agent {
				t.Error("parsed agent ID did not match expected")
			}
		})
	}
}
