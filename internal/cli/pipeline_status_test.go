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
	cwdTarget      app.Target
	target         app.Target
	statusOpts     app.PipelineStatusOptions
	commits        []string
	statusResult   *app.PipelineStatusResult
	statusesResult *app.PipelineStatusesResult
	statusCalls    int
	err            error
}

func (service *recordingPipelineStatusService) TargetFromCWD(context.Context) (app.Target, error) {
	if service.cwdTarget.Handle == "" && service.cwdTarget.Repo == "" && service.cwdTarget.RepoDID == "" {
		return app.Target{}, errors.New("unexpected target detection")
	}
	return service.cwdTarget, nil
}

func (service *recordingPipelineStatusService) PipelineStatus(_ context.Context, target app.Target, opts ...app.PipelineStatusOptions) (*app.PipelineStatusResult, error) {
	service.statusCalls++
	service.target = target
	if len(opts) > 0 {
		service.statusOpts = opts[0]
	}
	if service.err != nil {
		return nil, service.err
	}
	if service.statusResult != nil {
		return service.statusResult, nil
	}
	return &app.PipelineStatusResult{
		Branch:    "main",
		Commit:    strings.Repeat("a", 40),
		Succeeded: true,
		Pipeline:  &app.Pipeline{ID: "p1", Commit: strings.Repeat("a", 40)},
	}, nil
}

func (service *recordingPipelineStatusService) PipelineStatuses(_ context.Context, target app.Target, commits []string) (*app.PipelineStatusesResult, error) {
	service.target = target
	service.commits = append([]string(nil), commits...)
	if service.err != nil {
		return nil, service.err
	}
	if service.statusesResult != nil {
		return service.statusesResult, nil
	}
	return &app.PipelineStatusesResult{}, nil
}

func TestPipelineStatusCommand(t *testing.T) {
	command := newPipelineStatusCommand(&app.Service{})
	if command.Use != "status [handle/repo]" {
		t.Fatalf("command use = %q", command.Use)
	}
	if command.Args == nil {
		t.Fatal("pipeline status has no argument validator")
	}
	branchFlag := command.Flags().Lookup("branch")
	if branchFlag == nil || branchFlag.Shorthand != "b" {
		t.Fatalf("branch flag = %+v, want -b/--branch", branchFlag)
	}
	if command.Flags().Lookup("commit") == nil {
		t.Fatal("pipeline status missing --commit flag")
	}
	exitFlag := command.Flags().Lookup("exit-status")
	if exitFlag == nil || exitFlag.DefValue != "false" {
		t.Fatalf("exit-status flag = %+v", exitFlag)
	}
}

func TestPipelineStatusBranchAndTargetRouting(t *testing.T) {
	t.Run("no repo arg enables current branch detection", func(t *testing.T) {
		service := &recordingPipelineStatusService{cwdTarget: app.Target{Handle: "aly.gg", Repo: "tg"}}
		command := newPipelineStatusCommand(service)
		command.SetOut(&bytes.Buffer{})
		command.SetArgs(nil)
		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.target.String() != "aly.gg/tg" || !service.statusOpts.UseCurrentBranch || service.statusOpts.Branch != "" {
			t.Fatalf("target=%s opts=%+v", service.target, service.statusOpts)
		}
	})

	t.Run("explicit repo arg uses default branch fallback", func(t *testing.T) {
		service := &recordingPipelineStatusService{}
		command := newPipelineStatusCommand(service)
		command.SetOut(&bytes.Buffer{})
		command.SetArgs([]string{"aly.gg/tg"})
		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.target.String() != "aly.gg/tg" || service.statusOpts.UseCurrentBranch || service.statusOpts.Branch != "" {
			t.Fatalf("target=%s opts=%+v", service.target, service.statusOpts)
		}
	})

	t.Run("explicit -b passes branch without current branch detection and honors --exit-status", func(t *testing.T) {
		service := &recordingPipelineStatusService{
			cwdTarget: app.Target{Handle: "aly.gg", Repo: "tg"},
			statusResult: &app.PipelineStatusResult{
				Branch:      "feat/ci",
				Commit:      strings.Repeat("b", 40),
				HasFailures: true,
				Succeeded:   false,
				Pipeline:    &app.Pipeline{ID: "p-branch", Commit: strings.Repeat("b", 40), Workflows: []app.PipelineWorkflow{{Name: "test.yml", Status: "failed"}}},
			},
		}
		command := newPipelineStatusCommand(service)
		command.SilenceErrors = true
		command.SilenceUsage = true
		command.SetOut(&bytes.Buffer{})
		command.SetArgs([]string{"-b", "feat/ci"})
		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() without --exit-status error = %v", err)
		}
		if service.statusOpts.Branch != "feat/ci" || service.statusOpts.UseCurrentBranch {
			t.Fatalf("opts=%+v", service.statusOpts)
		}

		command = newPipelineStatusCommand(service)
		command.SilenceErrors = true
		command.SilenceUsage = true
		command.SetOut(&bytes.Buffer{})
		command.SetArgs([]string{"-b", "feat/ci", "--exit-status"})
		if err := command.Execute(); !errors.Is(err, errPipelineFailed) {
			t.Fatalf("Execute() with --exit-status error = %v, want %v", err, errPipelineFailed)
		}
	})

	t.Run("rejects --branch combined with --commit", func(t *testing.T) {
		service := &recordingPipelineStatusService{}
		command := newPipelineStatusCommand(service)
		command.SetOut(&bytes.Buffer{})
		command.SetErr(&bytes.Buffer{})
		command.SetArgs([]string{"--branch", "main", "--commit", strings.Repeat("a", 40)})
		err := command.Execute()
		if err == nil || !strings.Contains(err.Error(), "cannot combine --branch with --commit") {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.statusCalls != 0 {
			t.Fatalf("statusCalls = %d, want 0", service.statusCalls)
		}
	})

	t.Run("rejects empty --branch", func(t *testing.T) {
		service := &recordingPipelineStatusService{}
		command := newPipelineStatusCommand(service)
		command.SetOut(&bytes.Buffer{})
		command.SetErr(&bytes.Buffer{})
		command.SetArgs([]string{"--branch", "   "})
		err := command.Execute()
		if err == nil || !strings.Contains(err.Error(), "branch name cannot be empty") {
			t.Fatalf("Execute() error = %v", err)
		}
	})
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
