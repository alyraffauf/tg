package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

type recordingPipelineStatusService struct {
	target         app.Target
	commits        []string
	statusResult   *app.PipelineStatusResult
	statusesResult *app.PipelineStatusesResult
	err            error
}

func (service *recordingPipelineStatusService) TargetFromCWD(context.Context) (app.Target, error) {
	return app.Target{}, errors.New("unexpected target detection")
}

func (service *recordingPipelineStatusService) PipelineStatus(_ context.Context, target app.Target) (*app.PipelineStatusResult, error) {
	service.target = target
	return service.statusResult, service.err
}

func (service *recordingPipelineStatusService) PipelineStatuses(_ context.Context, target app.Target, commits []string) (*app.PipelineStatusesResult, error) {
	service.target = target
	service.commits = append([]string(nil), commits...)
	return service.statusesResult, service.err
}

func TestPipelineStatusCommand(t *testing.T) {
	command := newPipelineStatusCommand(&app.Service{})
	if command.Use != "status [handle/repo]" {
		t.Fatalf("command use = %q", command.Use)
	}
	if command.Args == nil {
		t.Fatal("pipeline status has no argument validator")
	}
	flag := command.Flags().Lookup("exit-status")
	if flag == nil || flag.DefValue != "false" {
		t.Fatalf("exit-status flag = %+v", flag)
	}
}

func TestPipelineStatusExitStatusDefaultBranch(t *testing.T) {
	for _, tc := range []struct {
		name        string
		args        []string
		succeeded   bool
		hasFailures bool
		wantErr     error
	}{
		{
			name:        "failed pipeline exits zero without flag",
			args:        []string{"owner.test/example", "--json"},
			succeeded:   false,
			hasFailures: true,
			wantErr:     nil,
		},
		{
			name:        "running pipeline exits zero without flag",
			args:        []string{"owner.test/example"},
			succeeded:   false,
			hasFailures: false,
			wantErr:     nil,
		},
		{
			name:        "succeeded pipeline exits zero with flag",
			args:        []string{"owner.test/example", "--exit-status", "--json"},
			succeeded:   true,
			hasFailures: false,
			wantErr:     nil,
		},
		{
			name:        "non-succeeded pipeline exits with errPipelineFailed when flag set",
			args:        []string{"owner.test/example", "--exit-status", "--json"},
			succeeded:   false,
			hasFailures: false,
			wantErr:     errPipelineFailed,
		},
		{
			name:        "failed pipeline exits with errPipelineFailed when flag set",
			args:        []string{"owner.test/example", "--exit-status"},
			succeeded:   false,
			hasFailures: true,
			wantErr:     errPipelineFailed,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workflowStatus := "success"
			if tc.hasFailures {
				workflowStatus = "failed"
			} else if !tc.succeeded {
				workflowStatus = "running"
			}
			service := &recordingPipelineStatusService{
				statusResult: &app.PipelineStatusResult{
					Commit:      "abcdef1234567890",
					HasFailures: tc.hasFailures,
					Succeeded:   tc.succeeded,
					Pipeline: &app.Pipeline{
						ID:        "pipe-1",
						Commit:    "abcdef1234567890",
						Workflows: []app.PipelineWorkflow{{ID: "ci.yml", Name: "ci.yml", Status: workflowStatus}},
					},
				},
			}
			command := newPipelineStatusCommand(service)
			command.SilenceErrors = true
			command.SilenceUsage = true
			command.Flags().Bool("json", false, "")
			command.Flags().Bool("markdown", false, "")
			command.SetArgs(tc.args)
			var stdout, stderr bytes.Buffer
			command.SetOut(&stdout)
			command.SetErr(&stderr)

			err := command.Execute()
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Execute() error = %v, want %v", err, tc.wantErr)
			}
			if !strings.Contains(stdout.String(), "pipe-1") {
				t.Fatalf("stdout missing pipeline output: %q", stdout.String())
			}
			if stderr.Len() != 0 {
				t.Fatalf("unexpected stderr = %q", stderr.String())
			}
		})
	}
}

func TestPipelineStatusExitStatusBatchCommits(t *testing.T) {
	commit := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name        string
		args        []string
		succeeded   bool
		hasFailures bool
		wantErr     error
	}{
		{
			name:        "failed batch exits zero without flag",
			args:        []string{"owner.test/example", "--commit", commit, "--json"},
			succeeded:   false,
			hasFailures: true,
			wantErr:     nil,
		},
		{
			name:        "succeeded batch exits zero with flag",
			args:        []string{"owner.test/example", "--commit", commit, "--exit-status", "--json"},
			succeeded:   true,
			hasFailures: false,
			wantErr:     nil,
		},
		{
			name:        "incomplete or non-succeeded batch fails with flag",
			args:        []string{"owner.test/example", "--commit", commit, "--exit-status", "--json"},
			succeeded:   false,
			hasFailures: false,
			wantErr:     errPipelineFailed,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := &recordingPipelineStatusService{
				statusesResult: &app.PipelineStatusesResult{
					Items:       []app.PipelineCommitStatus{{Commit: commit, State: "running"}},
					HasFailures: tc.hasFailures,
					Succeeded:   tc.succeeded,
				},
			}
			command := newPipelineStatusCommand(service)
			command.SilenceErrors = true
			command.SilenceUsage = true
			command.Flags().Bool("json", false, "")
			command.Flags().Bool("markdown", false, "")
			command.SetArgs(tc.args)
			var stdout, stderr bytes.Buffer
			command.SetOut(&stdout)
			command.SetErr(&stderr)

			err := command.Execute()
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Execute() error = %v, want %v", err, tc.wantErr)
			}
			if !strings.Contains(stdout.String(), commit) {
				t.Fatalf("stdout missing commit output: %q", stdout.String())
			}
			if stderr.Len() != 0 {
				t.Fatalf("unexpected stderr = %q", stderr.String())
			}
		})
	}
}
