package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

func TestPipelineRetryCommandFlags(t *testing.T) {
	command := newPipelineRetryCommand(&app.Service{})
	if command.Use != "retry <id>" {
		t.Fatalf("command use = %q", command.Use)
	}
	for _, name := range []string{"repo", "workflow", "failed"} {
		if command.Flags().Lookup(name) == nil {
			t.Errorf("pipeline retry has no --%s flag", name)
		}
	}
}

func TestPipelineRetryRejectsWorkflowWithFailed(t *testing.T) {
	command := newPipelineRetryCommand(&app.Service{})
	command.SetArgs([]string{"pipeline-123", "--workflow", "ci.yml", "--failed"})
	err := command.Execute()
	if err == nil || !strings.Contains(err.Error(), "[workflow failed]") {
		t.Fatalf("expected mutually exclusive workflow and failed flags, got %v", err)
	}
}

func TestRenderPipelineRetry(t *testing.T) {
	tests := []struct {
		name   string
		result app.PipelineRetryResult
		want   string
	}{
		{
			name:   "all workflows",
			result: app.PipelineRetryResult{Pipeline: "new-1", OriginalPipeline: "old-1"},
			want:   "Created pipeline new-1 from old-1.\n",
		},
		{
			name:   "single workflow",
			result: app.PipelineRetryResult{Pipeline: "new-1", OriginalPipeline: "old-1", Workflows: []string{"ci.yml"}},
			want:   "Created pipeline new-1 from old-1 for workflow ci.yml.\n",
		},
		{
			name:   "multiple workflows",
			result: app.PipelineRetryResult{Pipeline: "new-1", OriginalPipeline: "old-1", Workflows: []string{"ci.yml", "lint.yml"}},
			want:   "Created pipeline new-1 from old-1 for workflows ci.yml, lint.yml.\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			renderPipelineRetry(&output, &test.result)
			if output.String() != test.want {
				t.Fatalf("renderPipelineRetry() = %q, want %q", output.String(), test.want)
			}
		})
	}
}
