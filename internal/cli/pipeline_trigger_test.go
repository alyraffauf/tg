package cli

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

func TestPipelineTriggerCommandFlags(t *testing.T) {
	command := newPipelineTriggerCommand(&app.Service{})
	if command.Use != "trigger <revision>" {
		t.Fatalf("command use = %q", command.Use)
	}
	for _, name := range []string{"repo", "ref", "workflow", "input"} {
		if command.Flags().Lookup(name) == nil {
			t.Errorf("pipeline trigger has no --%s flag", name)
		}
	}
	if inputFlag := command.Flags().ShorthandLookup("i"); inputFlag == nil || inputFlag.Name != "input" {
		t.Errorf("pipeline trigger -i shorthand = %+v, want input", inputFlag)
	}
}

func TestPipelineTriggerInputFlagPreservesCommasAndRepeats(t *testing.T) {
	command := newPipelineTriggerCommand(&app.Service{})
	if err := command.ParseFlags([]string{
		"--ref", "refs/tags/v1.0.0",
		"-i", "TAGS=alpha,beta",
		"--input", "EXPR=a=b",
		"-i", "TAGS=gamma",
	}); err != nil {
		t.Fatalf("ParseFlags() error = %v", err)
	}
	gotRef, err := command.Flags().GetString("ref")
	if err != nil || gotRef != "refs/tags/v1.0.0" {
		t.Fatalf("ref = %q, %v", gotRef, err)
	}
	gotInputs, err := command.Flags().GetStringArray("input")
	if err != nil {
		t.Fatalf("GetStringArray(input) error = %v", err)
	}
	wantInputs := []string{"TAGS=alpha,beta", "EXPR=a=b", "TAGS=gamma"}
	if !slices.Equal(gotInputs, wantInputs) {
		t.Fatalf("inputs = %q, want %q", gotInputs, wantInputs)
	}
}

func TestPipelineTriggerRejectsBlankRefAndMalformedInput(t *testing.T) {
	commit := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "empty ref", args: []string{"--repo", "owner.test/repo", "--ref", "", commit}},
		{name: "blank ref", args: []string{"--repo", "owner.test/repo", "--ref", "   ", commit}},
		{name: "missing equals", args: []string{"--repo", "owner.test/repo", "-i", "INVALID", commit}},
		{name: "empty key", args: []string{"--repo", "owner.test/repo", "-i", "=value", commit}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := newPipelineTriggerCommand(&app.Service{})
			command.SilenceErrors = true
			command.SilenceUsage = true
			command.SetArgs(tc.args)
			if err := command.Execute(); err == nil {
				t.Fatalf("Execute(%q) succeeded, want error", tc.args)
			}
		})
	}
}

func TestPipelineTriggerReportsEveryPipelineAndEmptyResults(t *testing.T) {
	for _, test := range []struct {
		name   string
		result app.PipelineTriggerResult
		want   string
	}{
		{name: "multiple", result: app.PipelineTriggerResult{Pipeline: "first", Pipelines: []string{"first", "second"}, Message: "Started verification"}, want: "Triggered pipeline first.\nTriggered pipeline second.\nStarted verification\n"},
		{name: "none", result: app.PipelineTriggerResult{Message: "No matching workflows"}, want: "No pipelines were scheduled.\nNo matching workflows\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			renderPipelineTrigger(&output, &test.result)
			if output.String() != test.want {
				t.Fatalf("output = %q, want %q", output.String(), test.want)
			}
		})
	}
}

func TestPipelineTriggerMarkdownIncludesRefAndInputs(t *testing.T) {
	var output bytes.Buffer
	err := renderPipelineTriggerMarkdown(&output, &app.PipelineTriggerResult{
		Commit:    strings.Repeat("a", 40),
		Ref:       "refs/tags/v1.0.0",
		Pipeline:  "p1",
		Pipelines: []string{"p1"},
		Workflows: []string{"deploy.yml"},
		Inputs: []app.PipelineTriggerInput{
			{Key: "ENVIRONMENT", Value: "staging"},
			{Key: "TAGS", Value: "a,b"},
		},
	})
	if err != nil {
		t.Fatalf("renderPipelineTriggerMarkdown() error = %v", err)
	}
	got := output.String()
	for _, want := range []string{
		"- **Ref:** `refs/tags/v1.0.0`",
		"- **Inputs:** `ENVIRONMENT=staging`, `TAGS=a,b`",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("markdown = %q, missing %q", got, want)
		}
	}
}
