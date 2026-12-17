package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

type recordingPipelineStatusService struct {
	cwdTarget   app.Target
	target      app.Target
	statusOpts  app.PipelineStatusOptions
	commits     []string
	status      *app.PipelineStatusResult
	statuses    *app.PipelineStatusesResult
	statusCalls int
}

func (s *recordingPipelineStatusService) TargetFromCWD(context.Context) (app.Target, error) {
	return s.cwdTarget, nil
}

func (s *recordingPipelineStatusService) PipelineStatus(_ context.Context, target app.Target, opts ...app.PipelineStatusOptions) (*app.PipelineStatusResult, error) {
	s.statusCalls++
	s.target = target
	if len(opts) > 0 {
		s.statusOpts = opts[0]
	}
	if s.status != nil {
		return s.status, nil
	}
	return &app.PipelineStatusResult{
		Branch:   "main",
		Commit:   strings.Repeat("a", 40),
		Pipeline: &app.Pipeline{ID: "p1", Commit: strings.Repeat("a", 40)},
	}, nil
}

func (s *recordingPipelineStatusService) PipelineStatuses(_ context.Context, target app.Target, commits []string) (*app.PipelineStatusesResult, error) {
	s.target = target
	s.commits = append([]string(nil), commits...)
	if s.statuses != nil {
		return s.statuses, nil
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
	flag := command.Flags().Lookup("branch")
	if flag == nil || flag.Shorthand != "b" {
		t.Fatalf("branch flag = %+v, want -b/--branch", flag)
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

	t.Run("explicit -b passes branch without current branch detection", func(t *testing.T) {
		service := &recordingPipelineStatusService{cwdTarget: app.Target{Handle: "aly.gg", Repo: "tg"}}
		command := newPipelineStatusCommand(service)
		command.SetOut(&bytes.Buffer{})
		command.SetArgs([]string{"-b", "feat/ci"})
		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.statusOpts.Branch != "feat/ci" || service.statusOpts.UseCurrentBranch {
			t.Fatalf("opts=%+v", service.statusOpts)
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
