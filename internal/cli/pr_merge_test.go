package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

type testPullMergeService struct {
	called bool
	input  app.MergePullInput
	result *app.MergePullResult
	err    error
}

func (s *testPullMergeService) TargetFromCWD(context.Context) (app.Target, error) {
	return app.Target{Handle: "alice.example", Repo: "project"}, nil
}

func (s *testPullMergeService) MergePull(_ context.Context, input app.MergePullInput) (*app.MergePullResult, error) {
	s.called = true
	s.input = input
	if s.err != nil {
		return nil, s.err
	}
	if s.result != nil {
		return s.result, nil
	}
	return &app.MergePullResult{
		Rkey:           input.Rkey,
		Style:          string(input.Style),
		Merged:         true,
		StatusRecorded: true,
	}, nil
}

func TestPRMergeFlagsAndStyles(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		stdin       string
		wantStyle   app.MergeStyle
		wantMessage string
		wantAuthor  *app.MergeAuthor
	}{
		{
			name:      "default uses merge style",
			args:      []string{"--repo", "alice.example/project", "3m2zq4c6pmk2a"},
			wantStyle: app.MergeStyleMerge,
		},
		{
			name:        "explicit merge with message and author",
			args:        []string{"--repo", "alice.example/project", "--merge", "-m", "Custom merge", "--author", "Alice <alice@example.com>", "3m2zq4c6pmk2a"},
			wantStyle:   app.MergeStyleMerge,
			wantMessage: "Custom merge",
			wantAuthor:  &app.MergeAuthor{Name: "Alice", Email: "alice@example.com"},
		},
		{
			name:        "squash with stdin message",
			args:        []string{"--repo", "alice.example/project", "--squash", "--message", "-", "3m2zq4c6pmk2a"},
			stdin:       "    indented subject\n\ndetails\n\n",
			wantStyle:   app.MergeStyleSquash,
			wantMessage: "    indented subject\n\ndetails",
		},
		{
			name:      "rebase flag",
			args:      []string{"--repo", "alice.example/project", "--rebase", "3m2zq4c6pmk2a"},
			wantStyle: app.MergeStyleRebase,
		},
		{
			name:      "explicitly false rebase allows squash",
			args:      []string{"--repo", "alice.example/project", "--rebase=false", "--squash", "3m2zq4c6pmk2a"},
			wantStyle: app.MergeStyleSquash,
		},
		{
			name:        "explicitly false rebase allows custom message",
			args:        []string{"--repo", "alice.example/project", "--rebase=false", "-m", "Custom", "3m2zq4c6pmk2a"},
			wantStyle:   app.MergeStyleMerge,
			wantMessage: "Custom",
		},
		{
			name:        "stdin literal dash message preserved",
			args:        []string{"--repo", "alice.example/project", "--squash", "-m", "-", "3m2zq4c6pmk2a"},
			stdin:       "-",
			wantStyle:   app.MergeStyleSquash,
			wantMessage: "-",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			service := &testPullMergeService{}
			command := newPRMergeCommand(service)
			var stdout bytes.Buffer
			command.SetArgs(tc.args)
			command.SetIn(strings.NewReader(tc.stdin))
			command.SetOut(&stdout)
			command.SetErr(&bytes.Buffer{})

			if err := command.Execute(); err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			if !service.called {
				t.Fatal("MergePull() was not called")
			}
			if service.input.Rkey != "3m2zq4c6pmk2a" || service.input.Style != tc.wantStyle || service.input.Message != tc.wantMessage {
				t.Fatalf("input = %+v, want style=%q message=%q", service.input, tc.wantStyle, tc.wantMessage)
			}
			if tc.wantAuthor == nil {
				if service.input.Author != nil {
					t.Fatalf("Author = %+v, want nil", service.input.Author)
				}
			} else if service.input.Author == nil || service.input.Author.Name != tc.wantAuthor.Name || service.input.Author.Email != tc.wantAuthor.Email {
				t.Fatalf("Author = %+v, want %+v", service.input.Author, tc.wantAuthor)
			}
			if got := stdout.String(); got != "Pull request 3m2zq4c6pmk2a merged\n" {
				t.Fatalf("stdout = %q", got)
			}
		})
	}
}

func TestPRMergeFlagConflictsAndValidation(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		stdin string
	}{
		{
			name: "merge and squash conflict",
			args: []string{"--repo", "alice.example/project", "--merge", "--squash", "3m2zq4c6pmk2a"},
		},
		{
			name: "squash and rebase conflict",
			args: []string{"--repo", "alice.example/project", "--squash", "--rebase", "3m2zq4c6pmk2a"},
		},
		{
			name: "merge and rebase conflict",
			args: []string{"--repo", "alice.example/project", "--merge", "--rebase", "3m2zq4c6pmk2a"},
		},
		{
			name: "rebase and message conflict",
			args: []string{"--repo", "alice.example/project", "--rebase", "-m", "Custom", "3m2zq4c6pmk2a"},
		},
		{
			name: "rebase and author conflict",
			args: []string{"--repo", "alice.example/project", "--rebase", "--author", "Alice <alice@example.com>", "3m2zq4c6pmk2a"},
		},
		{
			name: "invalid author rejected before service call",
			args: []string{"--repo", "alice.example/project", "--squash", "--author", "not-an-author", "3m2zq4c6pmk2a"},
		},
		{
			name: "empty author rejected before service call",
			args: []string{"--repo", "alice.example/project", "--squash", "--author", "", "3m2zq4c6pmk2a"},
		},
		{
			name:  "oversized stdin message rejected",
			args:  []string{"--repo", "alice.example/project", "--squash", "-m", "-", "3m2zq4c6pmk2a"},
			stdin: strings.Repeat("a", app.MaxMergeCommitMessageBytes+1),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			service := &testPullMergeService{}
			command := newPRMergeCommand(service)
			command.SetArgs(tc.args)
			command.SetIn(strings.NewReader(tc.stdin))
			command.SetOut(&bytes.Buffer{})
			command.SetErr(&bytes.Buffer{})

			if err := command.Execute(); err == nil {
				t.Fatal("Execute() succeeded, want error")
			}
			if service.called {
				t.Fatal("MergePull() was called despite invalid flags")
			}
		})
	}
}

func TestPRMergeStructuredOutputsIncludeStyle(t *testing.T) {
	t.Run("json", func(t *testing.T) {
		service := &testPullMergeService{}
		command := newPRMergeCommand(service)
		command.Flags().Bool("json", false, "")
		command.Flags().Bool("markdown", false, "")
		var stdout bytes.Buffer
		command.SetArgs([]string{"--json", "--repo", "alice.example/project", "--squash", "3m2zq4c6pmk2a"})
		command.SetOut(&stdout)
		command.SetErr(&bytes.Buffer{})

		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		var result app.MergePullResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("Unmarshal() error = %v (stdout=%q)", err, stdout.String())
		}
		if result.Rkey != "3m2zq4c6pmk2a" || result.Style != "squash" || !result.Merged || !result.StatusRecorded {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("markdown", func(t *testing.T) {
		service := &testPullMergeService{}
		command := newPRMergeCommand(service)
		command.Flags().Bool("json", false, "")
		command.Flags().Bool("markdown", false, "")
		var stdout bytes.Buffer
		command.SetArgs([]string{"--markdown", "--repo", "alice.example/project", "--rebase", "3m2zq4c6pmk2a"})
		command.SetOut(&stdout)
		command.SetErr(&bytes.Buffer{})

		if err := command.Execute(); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		if !strings.Contains(stdout.String(), "- **Style:** rebase\n") {
			t.Fatalf("markdown stdout = %q", stdout.String())
		}
	})
}
