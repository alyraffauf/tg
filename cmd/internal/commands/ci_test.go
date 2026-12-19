package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"
	"github.com/spf13/cobra"

	"github.com/alyraffauf/tg/cmd/internal/app"
	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/cmd/internal/termui"
	"github.com/alyraffauf/tg/internal/base16"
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
		result backend.PipelineRetryResult
		want   string
	}{
		{
			name:   "all workflows",
			result: backend.PipelineRetryResult{Pipeline: "new-1", OriginalPipeline: "old-1"},
			want:   "Created pipeline new-1 from old-1.\n",
		},
		{
			name:   "single workflow",
			result: backend.PipelineRetryResult{Pipeline: "new-1", OriginalPipeline: "old-1", Workflows: []string{"ci.yml"}},
			want:   "Created pipeline new-1 from old-1 for workflow ci.yml.\n",
		},
		{
			name:   "multiple workflows",
			result: backend.PipelineRetryResult{Pipeline: "new-1", OriginalPipeline: "old-1", Workflows: []string{"ci.yml", "lint.yml"}},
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

func TestPipelineCancelCommandFlags(t *testing.T) {
	command := newPipelineCancelCommand(&app.Service{})
	if command.Use != "cancel <id>" {
		t.Fatalf("command use = %q", command.Use)
	}
	for _, name := range []string{"repo", "workflow"} {
		if command.Flags().Lookup(name) == nil {
			t.Errorf("pipeline cancel has no --%s flag", name)
		}
	}
}

func TestRenderPipelineCancellationForUncancellableSelection(t *testing.T) {
	var output bytes.Buffer
	renderPipelineCancellation(&output, &backend.PipelineCancelResult{Pipeline: "pipeline-123"}, true)

	const want = "None of the selected workflows are blocked, pending or running.\n"
	if output.String() != want {
		t.Fatalf("renderPipelineCancellation() = %q, want %q", output.String(), want)
	}
}

type recordingPipelineListService struct {
	cwdTarget backend.Target
	target    backend.Target
	opts      backend.PipelineListOptions
}

func (s *recordingPipelineListService) TargetFromCWD(context.Context) (backend.Target, error) {
	return s.cwdTarget, nil
}

func (s *recordingPipelineListService) ListPipelines(_ context.Context, target backend.Target, opts ...backend.PipelineListOptions) ([]backend.Pipeline, error) {
	s.target = target
	if len(opts) > 0 {
		s.opts = opts[0]
	}
	return nil, nil
}

func TestPipelineListRevisionFlagRouting(t *testing.T) {
	t.Run("CWD target enables local git resolution", func(t *testing.T) {
		service := &recordingPipelineListService{cwdTarget: backend.Target{Handle: "aly.gg", Repo: "tg"}}
		command := newPipelineListCommand(service)
		command.SetOut(&bytes.Buffer{})
		command.SetArgs([]string{"-r", "HEAD", "--revision", "main"})
		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.target.String() != "aly.gg/tg" || !service.opts.UseLocalGit || !slices.Equal(service.opts.Revisions, []string{"HEAD", "main"}) {
			t.Fatalf("target=%s opts=%+v", service.target, service.opts)
		}
	})

	t.Run("explicit target disables local git resolution", func(t *testing.T) {
		commit := strings.Repeat("a", 40)
		service := &recordingPipelineListService{}
		command := newPipelineListCommand(service)
		command.SetOut(&bytes.Buffer{})
		command.SetArgs([]string{"aly.gg/tg", "--revision", "master", "--commit", commit})
		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if service.target.String() != "aly.gg/tg" || service.opts.UseLocalGit || !slices.Equal(service.opts.Revisions, []string{"master"}) || !slices.Equal(service.opts.Commits, []string{commit}) {
			t.Fatalf("target=%s opts=%+v", service.target, service.opts)
		}
	})
}

func TestRenderPipelineList(t *testing.T) {
	var output bytes.Buffer
	RenderPipelineList(&output, []backend.Pipeline{{
		ID:        "pipeline-123",
		Commit:    "0123456789abcdef",
		CreatedAt: "2026-07-30T12:00:00Z",
		Trigger: map[string]any{
			"$type": "org.tangled.event.push",
			"ref":   "refs/heads/main",
		},
		Workflows: []backend.PipelineWorkflow{
			{Name: "test", Status: "success"},
			{Name: "lint", Status: "success"},
		},
	}})

	for _, expected := range []string{"TRIGGER", "push refs/heads/main", "✓ 2 passed", "0123456", "2026-07-30"} {
		if !strings.Contains(output.String(), expected) {
			t.Errorf("output missing %q:\n%s", expected, output.String())
		}
	}
}

func TestPipelineStatusSummary(t *testing.T) {
	originalIsTerminal := termui.IsTerminal
	t.Cleanup(func() { termui.IsTerminal = originalIsTerminal })

	workflows := []backend.PipelineWorkflow{
		{Name: "test", Status: "success"},
		{Name: "lint", Status: "running"},
		{Name: "build", Status: "failed"},
	}
	got := pipelineStatusSummary(&bytes.Buffer{}, workflows)
	const want = "✗ 1 failed · ● 1 running · ✓ 1 passed"
	if got != want {
		t.Fatalf("pipelineStatusSummary() = %q, want %q", got, want)
	}

	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	termui.IsTerminal = func(io.Writer) bool { return true }
	colored := pipelineStatusSummary(&bytes.Buffer{}, workflows)
	if !strings.Contains(colored, "\x1b[") {
		t.Fatalf("terminal summary has no color: %q", colored)
	}
}

func TestPipelineListCommandFlags(t *testing.T) {
	command := newPipelineListCommand(&app.Service{})
	for _, flag := range []string{"commit", "revision", "trigger", "limit"} {
		if command.Flags().Lookup(flag) == nil {
			t.Errorf("pipeline list missing --%s flag", flag)
		}
	}
}

func TestPipelineScheduleAndApprovalDisplay(t *testing.T) {
	if got := termui.PipelineTrigger(map[string]any{"$type": "org.tangled.ci.trigger.schedule", "ref": "refs/heads/main"}); got != "schedule refs/heads/main" {
		t.Fatalf("trigger=%s", got)
	}
	if got := pipelineStatusSummary(&bytes.Buffer{}, []backend.PipelineWorkflow{{Status: "blocked"}}); got != "○ 1 awaiting approval" {
		t.Fatalf("status=%s", got)
	}
	if got := termui.WorkflowStatusLabel("blocked"); got != "○ awaiting approval" {
		t.Fatalf("label=%s", got)
	}
}

func TestPipelineLogEventStreamColorPolicyIndependent(t *testing.T) {
	var stdout, stderr bytes.Buffer
	outEvent := backend.PipelineLogEvent{
		Data: &backend.PipelineLogData{Workflow: "build", Stream: "stdout", Content: "ok\n"},
	}
	errEvent := backend.PipelineLogEvent{
		Data: &backend.PipelineLogData{Workflow: "build", Stream: "stderr", Content: "warn\n"},
	}
	stdoutCaps := termui.TerminalCaps{Interactive: true, ColorEnabled: true, DarkBackground: true}
	stderrCaps := termui.TerminalCaps{}
	if err := renderPipelineLogEventStreams(&stdout, &stderr, outEvent, stdoutCaps, stderrCaps); err != nil {
		t.Fatal(err)
	}
	if err := renderPipelineLogEventStreams(&stdout, &stderr, errEvent, stdoutCaps, stderrCaps); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "\x1b[") {
		t.Fatalf("stdout should be colored when stdoutColor=true: %q", stdout.String())
	}
	if strings.Contains(stderr.String(), "\x1b[") {
		t.Fatalf("redirected stderr should not contain ANSI escapes: %q", stderr.String())
	}
}

func TestRenderSpindleInfoAndMarkdown(t *testing.T) {
	info := &backend.SpindleInfoResult{
		Host:            "https://spindle.example",
		DID:             "did:web:spindle.example",
		Version:         "1.0.0",
		Capabilities:    []string{"tangled1.0"},
		ContactEmail:    "ci@example.com",
		Healthy:         true,
		HealthStatus:    200,
		HealthLatencyMs: 18,
	}

	var human bytes.Buffer
	renderSpindleInfo(&human, info)
	for _, want := range []string{"https://spindle.example", "did:web:spindle.example", "1.0.0", "tangled1.0", "ci@example.com", "ok (HTTP 200, 18ms)"} {
		if !strings.Contains(human.String(), want) {
			t.Errorf("human output missing %q:\n%s", want, human.String())
		}
	}

	var md bytes.Buffer
	if err := termui.RenderSpindleInfoMarkdown(&md, info); err != nil {
		t.Fatalf("renderSpindleInfoMarkdown() error = %v", err)
	}
	for _, want := range []string{"# Spindle", "`https://spindle.example`", "`did:web:spindle.example`", "`tangled1.0`", "ok (HTTP 200, 18ms)"} {
		if !strings.Contains(md.String(), want) {
			t.Errorf("markdown output missing %q:\n%s", want, md.String())
		}
	}
}

func TestCommitStatusShowsWorkflowCountsOnce(t *testing.T) {
	oldTerm, oldWidth := termui.IsTerminal, termui.TerminalWidth
	t.Cleanup(func() { termui.IsTerminal, termui.TerminalWidth = oldTerm, oldWidth })
	termui.IsTerminal = func(io.Writer) bool { return true }
	termui.TerminalWidth = func(io.Writer) int { return 100 }
	t.Setenv("NO_COLOR", "1")
	var out bytes.Buffer
	renderPipelineStatuses(&out, &backend.PipelineStatusesResult{Items: []backend.PipelineCommitStatus{
		{Commit: "0123456", State: "running", Pipeline: &backend.Pipeline{ID: "pipe1", Workflows: []backend.PipelineWorkflow{{Status: "failed"}, {Status: "running"}}}},
		{Commit: "abcdef0", State: "pending", Pipeline: &backend.Pipeline{ID: "pipe2"}},
	}})
	text := out.String()
	if strings.Count(text, "running") != 1 || !strings.Contains(text, "1 failed") || !strings.Contains(text, "pending") || strings.Contains(text, "STATE") {
		t.Fatalf("expected one workflow summary and a fallback for a pending pipeline:\n%s", text)
	}
}

func TestNarrowPipelineStatusKeepsRunningState(t *testing.T) {
	oldTerm, oldWidth := termui.IsTerminal, termui.TerminalWidth
	t.Cleanup(func() { termui.IsTerminal, termui.TerminalWidth = oldTerm, oldWidth })
	termui.IsTerminal = func(io.Writer) bool { return true }
	termui.TerminalWidth = func(io.Writer) int { return 36 }
	t.Setenv("NO_COLOR", "1")
	run := backend.Pipeline{ID: "3n4xud2vmn722", Commit: "a0c2a83", Workflows: []backend.PipelineWorkflow{{Status: "failed"}, {Status: "running"}}}
	var out bytes.Buffer
	renderPipelineStatuses(&out, &backend.PipelineStatusesResult{Items: []backend.PipelineCommitStatus{
		{Commit: run.Commit, State: "running", Pipeline: &run},
	}})
	RenderPipelineList(&out, []backend.Pipeline{run})
	renderPipelineTable(&out, []backend.Pipeline{run}, true)
	if strings.Count(out.String(), "● running") != 3 || strings.Count(out.String(), run.ID) != 3 {
		t.Fatalf("expected active pipeline ID and status in all three tables:\n%s", out.String())
	}
}

func TestCommitStatusStylesFallback(t *testing.T) {
	old := termui.SetTerminalConfig(termui.TerminalConfig{Color: termui.ColorAlways})
	t.Cleanup(func() { termui.SetTerminalConfig(old) })
	var out bytes.Buffer
	renderPipelineStatuses(&out, &backend.PipelineStatusesResult{Items: []backend.PipelineCommitStatus{
		{Commit: "abcdef0", State: "\x1b[2Jpending", Pipeline: &backend.Pipeline{ID: "pipe2"}},
	}})
	if !strings.Contains(out.String(), "○ pending\x1b[") || strings.Contains(out.String(), "\x1b[2J") {
		t.Fatalf("expected a sanitized and styled pending status, got %q", out.String())
	}
}

func TestRenderPipelineStatusesPlainAndMarkdown(t *testing.T) {
	result := &backend.PipelineStatusesResult{
		Items: []backend.PipelineCommitStatus{{
			Commit: "0123456789abcdef0123456789abcdef01234567",
			State:  "failed",
			Pipeline: &backend.Pipeline{
				ID:        "pipe1",
				Commit:    "0123456789abcdef0123456789abcdef01234567",
				CreatedAt: "2026-10-01T12:00:00Z",
				Workflows: []backend.PipelineWorkflow{{Name: "test.yml", Status: "failed"}},
			},
		}},
		HasFailures: true,
	}

	var plain bytes.Buffer
	renderPipelineStatuses(&plain, result)
	for _, want := range []string{"0123456", "pipe1", "failed", "1 failed"} {
		if !strings.Contains(plain.String(), want) {
			t.Errorf("plain output missing %q:\n%s", want, plain.String())
		}
	}

	var md bytes.Buffer
	if err := termui.RenderPipelineStatusesMarkdown(&md, result); err != nil {
		t.Fatalf("renderPipelineStatusesMarkdown() error = %v", err)
	}
	for _, want := range []string{"| Commit | Pipeline | Status | Workflows | Created |", "`0123456`", "`pipe1`", "failed"} {
		if !strings.Contains(md.String(), want) {
			t.Errorf("markdown output missing %q:\n%s", want, md.String())
		}
	}
}

type recordingPipelineStatusService struct {
	cwdTarget      backend.Target
	target         backend.Target
	statusOpts     backend.PipelineStatusOptions
	commits        []string
	statusResult   *backend.PipelineStatusResult
	statusesResult *backend.PipelineStatusesResult
	statusCalls    int
	err            error
}

func (service *recordingPipelineStatusService) TargetFromCWD(context.Context) (backend.Target, error) {
	if service.cwdTarget.Handle == "" && service.cwdTarget.Repo == "" && service.cwdTarget.RepoDID == "" {
		return backend.Target{}, errors.New("unexpected target detection")
	}
	return service.cwdTarget, nil
}

func (service *recordingPipelineStatusService) PipelineStatus(_ context.Context, target backend.Target, opts ...backend.PipelineStatusOptions) (*backend.PipelineStatusResult, error) {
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
	return &backend.PipelineStatusResult{
		Branch:    "main",
		Commit:    strings.Repeat("a", 40),
		Succeeded: true,
		Pipeline:  &backend.Pipeline{ID: "p1", Commit: strings.Repeat("a", 40)},
	}, nil
}

func (service *recordingPipelineStatusService) PipelineStatuses(_ context.Context, target backend.Target, commits []string) (*backend.PipelineStatusesResult, error) {
	service.target = target
	service.commits = append([]string(nil), commits...)
	if service.err != nil {
		return nil, service.err
	}
	if service.statusesResult != nil {
		return service.statusesResult, nil
	}
	return &backend.PipelineStatusesResult{}, nil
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
		service := &recordingPipelineStatusService{cwdTarget: backend.Target{Handle: "aly.gg", Repo: "tg"}}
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
			cwdTarget: backend.Target{Handle: "aly.gg", Repo: "tg"},
			statusResult: &backend.PipelineStatusResult{
				Branch:      "feat/ci",
				Commit:      strings.Repeat("b", 40),
				HasFailures: true,
				Succeeded:   false,
				Pipeline:    &backend.Pipeline{ID: "p-branch", Commit: strings.Repeat("b", 40), Workflows: []backend.PipelineWorkflow{{Name: "test.yml", Status: "failed"}}},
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
		if err := command.Execute(); !errors.Is(err, ErrPipelineFailed) {
			t.Fatalf("Execute() with --exit-status error = %v, want %v", err, ErrPipelineFailed)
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
			wantErr:     ErrPipelineFailed,
		},
		{
			name:        "failed pipeline exits with errPipelineFailed when flag set",
			args:        []string{"owner.test/example", "--exit-status"},
			succeeded:   false,
			hasFailures: true,
			wantErr:     ErrPipelineFailed,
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
				statusResult: &backend.PipelineStatusResult{
					Commit:      "abcdef1234567890",
					HasFailures: tc.hasFailures,
					Succeeded:   tc.succeeded,
					Pipeline: &backend.Pipeline{
						ID:        "pipe-1",
						Commit:    "abcdef1234567890",
						Workflows: []backend.PipelineWorkflow{{ID: "ci.yml", Name: "ci.yml", Status: workflowStatus}},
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
			wantErr:     ErrPipelineFailed,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := &recordingPipelineStatusService{
				statusesResult: &backend.PipelineStatusesResult{
					Items:       []backend.PipelineCommitStatus{{Commit: commit, State: "running"}},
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
		result backend.PipelineTriggerResult
		want   string
	}{
		{name: "multiple", result: backend.PipelineTriggerResult{Pipeline: "first", Pipelines: []string{"first", "second"}, Message: "Started verification"}, want: "Triggered pipeline first.\nTriggered pipeline second.\nStarted verification\n"},
		{name: "none", result: backend.PipelineTriggerResult{Message: "No matching workflows"}, want: "No pipelines were scheduled.\nNo matching workflows\n"},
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

func TestRenderPipelineDetail(t *testing.T) {
	pipeline := &backend.Pipeline{
		ID:        "pipeline-123",
		Commit:    "0123456789abcdef",
		CreatedAt: "2026-07-30T12:00:00Z",
		Trigger:   map[string]any{"$type": "org.tangled.ci.trigger.manual", "ref": "main"},
		Workflows: []backend.PipelineWorkflow{{
			Name: "test", Status: "failed", StartedAt: "2026-07-30T12:01:00Z",
			FinishedAt: "2026-07-30T12:02:00Z", Error: "exit status 1",
		}},
	}

	var output bytes.Buffer
	renderPipelineDetail(&output, pipeline)
	for _, expected := range []string{"ID:", "pipeline-123", "Trigger:", "manual main", "WORKFLOW", "✗ failed", "exit status 1"} {
		if !strings.Contains(output.String(), expected) {
			t.Errorf("output missing %q:\n%s", expected, output.String())
		}
	}
	if strings.Contains(output.String(), "Workflows") {
		t.Errorf("output contains redundant workflow heading:\n%s", output.String())
	}
}

func TestPipelineViewRepoFlag(t *testing.T) {
	command := newPipelineViewCommand(&app.Service{})
	flag := command.Flags().Lookup("repo")
	if flag == nil {
		t.Fatal("pipeline view has no --repo flag")
	}
	if flag.Shorthand != "R" || flag.Usage != "Target repository as handle/repo" {
		t.Fatalf("repo flag = %+v", flag)
	}
	if command.Use != "view <id>" {
		t.Fatalf("command use = %q, want view <id>", command.Use)
	}
}

type fakeSecretService struct {
	cwdTarget  backend.Target
	cwdErr     error
	listResult *backend.SecretListResult
	listErr    error
	listTarget backend.Target
	addTarget  backend.Target
	addKey     string
	addValue   string
	addErr     error
	deleteTgt  backend.Target
	deleteKey  string
	deleteErr  error
}

func (f *fakeSecretService) TargetFromCWD(context.Context) (backend.Target, error) {
	return f.cwdTarget, f.cwdErr
}

func (f *fakeSecretService) ListSecrets(_ context.Context, target backend.Target) (*backend.SecretListResult, error) {
	f.listTarget = target
	return f.listResult, f.listErr
}

func (f *fakeSecretService) AddSecret(_ context.Context, target backend.Target, key, value string) (*backend.SecretAddResult, error) {
	f.addTarget = target
	f.addKey = key
	f.addValue = value
	if f.addErr != nil {
		return nil, f.addErr
	}
	return &backend.SecretAddResult{Key: key, Added: true}, nil
}

func (f *fakeSecretService) DeleteSecret(_ context.Context, target backend.Target, key string) (*backend.SecretDeleteResult, error) {
	f.deleteTgt = target
	f.deleteKey = key
	if f.deleteErr != nil {
		return nil, f.deleteErr
	}
	return &backend.SecretDeleteResult{Key: key, Deleted: true}, nil
}

func wrapSecretCommand(sub *cobra.Command) *cobra.Command {
	root := &cobra.Command{Use: "tg", SilenceErrors: true, SilenceUsage: true}
	root.PersistentFlags().Bool("json", false, "")
	root.PersistentFlags().Bool("markdown", false, "")
	root.AddCommand(sub)
	return root
}

func TestSecretListFormatsAndTargetModes(t *testing.T) {
	items := []backend.SecretItem{{
		Key:       "DEPLOY_TOKEN",
		CreatedAt: "2026-12-01T00:00:00Z",
		CreatedBy: backend.Author{DID: "did:plc:alice", Handle: "alice.test"},
	}}

	t.Run("positional repo plain output", func(t *testing.T) {
		svc := &fakeSecretService{listResult: &backend.SecretListResult{Items: items}}
		root := wrapSecretCommand(newSecretListCommand(svc))
		var stdout, stderr bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.SetArgs([]string{"list", "owner.test/repo"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if svc.listTarget.String() != "owner.test/repo" {
			t.Fatalf("target = %q", svc.listTarget.String())
		}
		out := stdout.String()
		if !strings.Contains(out, "DEPLOY_TOKEN") || !strings.Contains(out, "alice.test") || !strings.Contains(out, termui.ShortDate(items[0].CreatedAt)) {
			t.Fatalf("stdout = %q", out)
		}
	})

	t.Run("flag repo json output", func(t *testing.T) {
		svc := &fakeSecretService{listResult: &backend.SecretListResult{Items: items}}
		root := wrapSecretCommand(newSecretListCommand(svc))
		var stdout bytes.Buffer
		root.SetOut(&stdout)
		root.SetArgs([]string{"list", "--repo", "owner.test/repo", "--json"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		var decoded backend.SecretListResult
		if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
			t.Fatalf("json.Unmarshal() error = %v; stdout=%q", err, stdout.String())
		}
		if len(decoded.Items) != 1 || decoded.Items[0].Key != "DEPLOY_TOKEN" {
			t.Fatalf("decoded = %+v", decoded)
		}
	})

	t.Run("markdown output", func(t *testing.T) {
		svc := &fakeSecretService{
			cwdTarget:  backend.Target{Handle: "owner.test", Repo: "repo"},
			listResult: &backend.SecretListResult{Items: items},
		}
		root := wrapSecretCommand(newSecretListCommand(svc))
		var stdout bytes.Buffer
		root.SetOut(&stdout)
		root.SetArgs([]string{"list", "--markdown"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		out := stdout.String()
		if !strings.Contains(out, "`DEPLOY_TOKEN`") || !strings.Contains(out, "alice.test") {
			t.Fatalf("markdown = %q", out)
		}
	})

	t.Run("empty markdown and plain output", func(t *testing.T) {
		svc := &fakeSecretService{
			cwdTarget:  backend.Target{Handle: "owner.test", Repo: "repo"},
			listResult: &backend.SecretListResult{Items: []backend.SecretItem{}},
		}
		root := wrapSecretCommand(newSecretListCommand(svc))
		var stdout bytes.Buffer
		root.SetOut(&stdout)
		root.SetArgs([]string{"list", "--markdown"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if stdout.String() != "_No secrets found._\n" {
			t.Fatalf("empty markdown = %q", stdout.String())
		}

		stdout.Reset()
		root = wrapSecretCommand(newSecretListCommand(svc))
		root.SetOut(&stdout)
		root.SetArgs([]string{"list"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if !strings.Contains(stdout.String(), "No secrets found.") {
			t.Fatalf("empty plain = %q", stdout.String())
		}
	})

	t.Run("rejects both repo flag and positional arg", func(t *testing.T) {
		svc := &fakeSecretService{}
		root := wrapSecretCommand(newSecretListCommand(svc))
		root.SetArgs([]string{"list", "--repo", "owner.test/repo", "other.test/repo"})
		if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "cannot specify both") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("interactive rendering sanitizes escape sequences and falls back to DID", func(t *testing.T) {
		originalIsTerminal := termui.IsTerminal
		originalTerminalWidth := termui.TerminalWidth
		t.Cleanup(func() {
			termui.IsTerminal = originalIsTerminal
			termui.TerminalWidth = originalTerminalWidth
		})
		termui.IsTerminal = func(io.Writer) bool { return true }
		termui.TerminalWidth = func(io.Writer) int { return 100 }
		t.Setenv("NO_COLOR", "1")

		var out bytes.Buffer
		renderSecretList(&out, []backend.SecretItem{{
			Key:       "DEPLOY_\x1b[31mTOKEN",
			CreatedAt: "2026-12-01T12:00:00Z",
			CreatedBy: backend.Author{DID: "did:plc:alice"},
		}})
		rendered := out.String()
		if strings.Contains(rendered, "\x1b") {
			t.Fatalf("interactive output retained escape sequence: %q", rendered)
		}
		if !strings.Contains(rendered, "did:plc:alice") || !strings.Contains(rendered, "1 secret") {
			t.Fatalf("interactive output = %q", rendered)
		}
	})
}

func TestSecretAddPipedStdinHandling(t *testing.T) {
	originalIsTerminalInput := termui.IsTerminalInput
	t.Cleanup(func() { termui.IsTerminalInput = originalIsTerminalInput })
	termui.IsTerminalInput = func(io.Reader) bool { return false }

	maxVal := strings.Repeat("a", backend.MaxSecretValueBytes)
	tests := []struct {
		name      string
		stdin     string
		wantValue string
		wantErr   string
	}{
		{name: "strips trailing LF", stdin: "my-token\n", wantValue: "my-token"},
		{name: "strips trailing CRLF", stdin: "my-token\r\n", wantValue: "my-token"},
		{name: "preserves no trailing newline", stdin: "my-token", wantValue: "my-token"},
		{name: "strips only one trailing newline", stdin: "line1\nline2\n\n", wantValue: "line1\nline2\n"},
		{name: "preserves surrounding spaces", stdin: "  spaced  \n", wantValue: "  spaced  "},
		{name: "accepts max bytes with CRLF", stdin: maxVal + "\r\n", wantValue: maxVal},
		{name: "rejects empty stdin", stdin: "", wantErr: "cannot be empty"},
		{name: "rejects newline-only stdin", stdin: "\n", wantErr: "cannot be empty"},
		{name: "rejects invalid utf8", stdin: string([]byte{0xff, 0xfe, 'a'}), wantErr: "valid UTF-8"},
		{name: "rejects oversized payload", stdin: strings.Repeat("a", backend.MaxSecretValueBytes+1), wantErr: "exceeds maximum length"},
		{name: "rejects oversized multibyte utf8 cleanly as length error", stdin: strings.Repeat("a", backend.MaxSecretValueBytes-1) + "🎉", wantErr: "exceeds maximum length"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeSecretService{cwdTarget: backend.Target{Handle: "owner.test", Repo: "repo"}}
			root := wrapSecretCommand(newSecretAddCommand(svc))
			var stdout, stderr bytes.Buffer
			root.SetIn(strings.NewReader(tc.stdin))
			root.SetOut(&stdout)
			root.SetErr(&stderr)
			root.SetArgs([]string{"add", "DEPLOY_TOKEN"})
			err := root.Execute()
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want substring %q", err, tc.wantErr)
				}
				if svc.addKey != "" {
					t.Fatalf("AddSecret called unexpectedly with key %q", svc.addKey)
				}
				return
			}
			if err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			if svc.addKey != "DEPLOY_TOKEN" || svc.addValue != tc.wantValue {
				t.Fatalf("AddSecret(%q, %q), want (%q, %q)", svc.addKey, svc.addValue, "DEPLOY_TOKEN", tc.wantValue)
			}
			if strings.Contains(stdout.String(), tc.wantValue) || strings.Contains(stderr.String(), tc.wantValue) {
				t.Fatalf("output leaked secret value: stdout=%q stderr=%q", stdout.String(), stderr.String())
			}
			if !strings.Contains(stdout.String(), "Added secret DEPLOY_TOKEN.") {
				t.Fatalf("stdout = %q", stdout.String())
			}
		})
	}
}

func TestSecretAddValueFlag(t *testing.T) {
	originalIsTerminalInput := termui.IsTerminalInput
	t.Cleanup(func() { termui.IsTerminalInput = originalIsTerminalInput })
	termui.IsTerminalInput = func(io.Reader) bool { return true }

	t.Run("explicit value preserves literal newline and skips prompt", func(t *testing.T) {
		svc := &fakeSecretService{}
		root := wrapSecretCommand(newSecretAddCommand(svc))
		var stdout, stderr bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.SetArgs([]string{"add", "API_KEY", "--repo", "owner.test/repo", "--value", "secret\n", "--json"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if svc.addValue != "secret\n" || svc.addTarget.String() != "owner.test/repo" {
			t.Fatalf("got target=%q value=%q", svc.addTarget.String(), svc.addValue)
		}
		if stderr.Len() != 0 {
			t.Fatalf("unexpected stderr prompt: %q", stderr.String())
		}
		var decoded backend.SecretAddResult
		if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
			t.Fatalf("json.Unmarshal() error = %v", err)
		}
		if !decoded.Added || decoded.Key != "API_KEY" {
			t.Fatalf("decoded = %+v", decoded)
		}
		if strings.Contains(stdout.String(), "secret") {
			t.Fatalf("json output leaked secret value: %q", stdout.String())
		}
	})

	t.Run("explicit empty value errors without reading stdin", func(t *testing.T) {
		svc := &fakeSecretService{cwdTarget: backend.Target{Handle: "owner.test", Repo: "repo"}}
		root := wrapSecretCommand(newSecretAddCommand(svc))
		root.SetIn(strings.NewReader("should-not-be-read\n"))
		root.SetArgs([]string{"add", "API_KEY", "--value", ""})
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), "cannot be empty") {
			t.Fatalf("error = %v", err)
		}
		if svc.addKey != "" {
			t.Fatalf("AddSecret called unexpectedly")
		}
	})
}

func TestSecretAddHiddenPrompt(t *testing.T) {
	originalIsTerminalInput := termui.IsTerminalInput
	originalReadPasswordInput := readPasswordInput
	t.Cleanup(func() {
		termui.IsTerminalInput = originalIsTerminalInput
		readPasswordInput = originalReadPasswordInput
	})
	termui.IsTerminalInput = func(io.Reader) bool { return true }

	t.Run("prompts on stderr and keeps json stdout clean", func(t *testing.T) {
		prompted := false
		readPasswordInput = func(io.Reader) ([]byte, error) {
			prompted = true
			return []byte("hidden-secret-value\r"), nil
		}
		svc := &fakeSecretService{cwdTarget: backend.Target{Handle: "owner.test", Repo: "repo"}}
		root := wrapSecretCommand(newSecretAddCommand(svc))
		var stdout, stderr bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.SetArgs([]string{"add", "DEPLOY_TOKEN", "--json"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if !prompted || svc.addValue != "hidden-secret-value" {
			t.Fatalf("prompted=%t value=%q", prompted, svc.addValue)
		}
		if !strings.Contains(stderr.String(), "Secret value for DEPLOY_TOKEN: \n") {
			t.Fatalf("stderr = %q", stderr.String())
		}
		if strings.Contains(stderr.String(), "hidden-secret-value") || strings.Contains(stdout.String(), "hidden-secret-value") {
			t.Fatalf("secret leaked: stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
		var decoded backend.SecretAddResult
		if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
			t.Fatalf("json.Unmarshal() error = %v; stdout=%q", err, stdout.String())
		}
		if !decoded.Added || decoded.Key != "DEPLOY_TOKEN" {
			t.Fatalf("decoded = %+v", decoded)
		}
	})

	t.Run("rejects invalid key before prompting", func(t *testing.T) {
		prompted := false
		readPasswordInput = func(io.Reader) ([]byte, error) {
			prompted = true
			return []byte("value"), nil
		}
		svc := &fakeSecretService{cwdTarget: backend.Target{Handle: "owner.test", Repo: "repo"}}
		root := wrapSecretCommand(newSecretAddCommand(svc))
		root.SetArgs([]string{"add", "bad-key"})
		if err := root.Execute(); err == nil {
			t.Fatal("Execute() = nil, want invalid key error")
		}
		if prompted {
			t.Fatal("prompted before validating secret key")
		}
	})

	t.Run("rejects missing repo before prompting", func(t *testing.T) {
		prompted := false
		readPasswordInput = func(io.Reader) ([]byte, error) {
			prompted = true
			return []byte("value"), nil
		}
		svc := &fakeSecretService{cwdErr: errors.New("not in a git repo")}
		root := wrapSecretCommand(newSecretAddCommand(svc))
		root.SetArgs([]string{"add", "VALID_KEY"})
		if err := root.Execute(); err == nil {
			t.Fatal("Execute() = nil, want target error")
		}
		if prompted {
			t.Fatal("prompted before resolving repository target")
		}
	})

	t.Run("handles cancelled prompt cleanly", func(t *testing.T) {
		readPasswordInput = func(io.Reader) ([]byte, error) {
			return nil, errors.New("interrupted")
		}
		svc := &fakeSecretService{cwdTarget: backend.Target{Handle: "owner.test", Repo: "repo"}}
		root := wrapSecretCommand(newSecretAddCommand(svc))
		var stderr bytes.Buffer
		root.SetErr(&stderr)
		root.SetArgs([]string{"add", "VALID_KEY"})
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), "interrupted") {
			t.Fatalf("error = %v", err)
		}
		if !strings.HasSuffix(stderr.String(), "\n") {
			t.Fatalf("stderr missing trailing newline: %q", stderr.String())
		}
	})
}

func TestSecretDeleteFormats(t *testing.T) {
	t.Run("human output", func(t *testing.T) {
		svc := &fakeSecretService{}
		root := wrapSecretCommand(newSecretDeleteCommand(svc))
		var stdout bytes.Buffer
		root.SetOut(&stdout)
		root.SetArgs([]string{"delete", "DEPLOY_TOKEN", "--repo", "owner.test/repo"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if svc.deleteTgt.String() != "owner.test/repo" || svc.deleteKey != "DEPLOY_TOKEN" {
			t.Fatalf("delete = (%q, %q)", svc.deleteTgt.String(), svc.deleteKey)
		}
		if stdout.String() != "Deleted secret DEPLOY_TOKEN.\n" {
			t.Fatalf("stdout = %q", stdout.String())
		}
	})

	t.Run("json and markdown output", func(t *testing.T) {
		svc := &fakeSecretService{cwdTarget: backend.Target{Handle: "owner.test", Repo: "repo"}}
		root := wrapSecretCommand(newSecretDeleteCommand(svc))
		var stdout bytes.Buffer
		root.SetOut(&stdout)
		root.SetArgs([]string{"delete", "DEPLOY_TOKEN", "--json"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		var decoded backend.SecretDeleteResult
		if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
			t.Fatalf("json.Unmarshal() error = %v", err)
		}
		if !decoded.Deleted || decoded.Key != "DEPLOY_TOKEN" {
			t.Fatalf("decoded = %+v", decoded)
		}

		stdout.Reset()
		root = wrapSecretCommand(newSecretDeleteCommand(svc))
		root.SetOut(&stdout)
		root.SetArgs([]string{"delete", "DEPLOY_TOKEN", "--markdown"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if !strings.Contains(stdout.String(), "`DEPLOY_TOKEN`") || !strings.Contains(stdout.String(), "true") {
			t.Fatalf("markdown = %q", stdout.String())
		}
	})
}

func TestPipelineLogsDownsampleTrueColorForANSI16Profile(t *testing.T) {
	mocha, ok := base16.LookupPreset("catppuccin-mocha")
	if !ok {
		t.Fatal("missing catppuccin-mocha preset")
	}
	prevCfg := termui.SetTerminalConfig(termui.TerminalConfig{
		Color:  termui.ColorAlways,
		Theme:  mocha.Slug,
		Base16: &mocha,
	})
	t.Cleanup(func() { termui.SetTerminalConfig(prevCfg) })

	origIsTerm := termui.IsTerminal
	origDetect := termui.DetectColorProfile
	t.Cleanup(func() {
		termui.IsTerminal = origIsTerm
		termui.DetectColorProfile = origDetect
		termui.TerminalCacheMu.Lock()
		clear(termui.ColorProfileCache)
		termui.TerminalCacheMu.Unlock()
	})

	outFile, err := os.CreateTemp(t.TempDir(), "log-out-*")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = outFile.Close() }()

	termui.IsTerminal = func(io.Writer) bool { return true }
	termui.DetectColorProfile = func(*os.File) colorprofile.Profile { return colorprofile.ANSI }
	termui.TerminalCacheMu.Lock()
	clear(termui.ColorProfileCache)
	termui.TerminalCacheMu.Unlock()

	cmd := &cobra.Command{}
	handler := newPipelineLogEventHandler(cmd, outFile, outFile, termui.ResolvedOutputMode{Kind: termui.OutputHuman})
	if handleErr := handler(backend.PipelineLogEvent{
		Data: &backend.PipelineLogData{Workflow: "build", Stream: "stderr", Content: "warn line\n"},
	}); handleErr != nil {
		t.Fatalf("handler error = %v", handleErr)
	}

	raw, err := os.ReadFile(outFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	output := string(raw)
	if !strings.Contains(output, "\x1b[") || !strings.Contains(output, "warn line") {
		t.Fatalf("expected ANSI-styled log output, got %q", output)
	}
	if strings.Contains(output, "38;2;") {
		t.Fatalf("ANSI-16 profile should downsample truecolor RGB sequences, got %q", output)
	}
}
