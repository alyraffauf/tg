package cli

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

type fakeRepoEditService struct {
	called    bool
	cwdCalled bool
	gotTarget app.Target
	gotInput  app.EditRepoInput
	result    *app.RepoEditResult
	err       error
	cwdTarget app.Target
	cwdErr    error
}

func (f *fakeRepoEditService) TargetFromCWD(context.Context) (app.Target, error) {
	f.cwdCalled = true
	return f.cwdTarget, f.cwdErr
}

func (f *fakeRepoEditService) EditRepo(_ context.Context, target app.Target, in app.EditRepoInput) (*app.RepoEditResult, error) {
	f.called = true
	f.gotTarget = target
	f.gotInput = in
	if f.err != nil {
		return nil, f.err
	}
	if f.result != nil {
		return f.result, nil
	}
	return &app.RepoEditResult{URI: "at://did:plc:repo/org.tangled.repo.manifest/self"}, nil
}

func TestRepoEditTopicFlags(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantTopics *[]string
		wantAdd    []string
		wantRemove []string
	}{
		{
			name:       "replace topics repeatable preserves commas",
			args:       []string{"alice.test/demo", "--topic", "go", "--topic", "one,two"},
			wantTopics: &[]string{"go", "one,two"},
		},
		{
			name:       "no-topics clears all topics",
			args:       []string{"alice.test/demo", "--no-topics"},
			wantTopics: &[]string{},
		},
		{
			name:       "add-topic and remove-topic repeatable preserve commas",
			args:       []string{"alice.test/demo", "--add-topic", "go", "--add-topic", "a,b", "--remove-topic", "old"},
			wantAdd:    []string{"go", "a,b"},
			wantRemove: []string{"old"},
		},
		{
			name:       "legacy add-label and remove-label still work",
			args:       []string{"alice.test/demo", "--add-label", "go,cli", "--remove-label", "old"},
			wantAdd:    []string{"go", "cli"},
			wantRemove: []string{"old"},
		},
		{
			name:    "combine add-topic with legacy add-label",
			args:    []string{"alice.test/demo", "--add-topic", "go", "--add-label", "cli"},
			wantAdd: []string{"go", "cli"},
		},
		{
			name:       "explicit no-topics=false combines with topic replacement",
			args:       []string{"alice.test/demo", "--no-topics=false", "--topic", "go"},
			wantTopics: &[]string{"go"},
		},
		{
			name:       "explicit no-topics=false combines with incremental topic edit",
			args:       []string{"alice.test/demo", "--no-topics=false", "--add-topic", "go", "--remove-topic", "old"},
			wantAdd:    []string{"go"},
			wantRemove: []string{"old"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeRepoEditService{}
			command := newRepoEditCommand(svc)
			var stdout, stderr bytes.Buffer
			command.SetOut(&stdout)
			command.SetErr(&stderr)
			command.Flags().Bool("json", false, "")
			command.SetArgs(tc.args)

			if err := command.Execute(); err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			if !svc.called {
				t.Fatal("EditRepo was not called")
			}
			if svc.gotTarget != (app.Target{Handle: "alice.test", Repo: "demo"}) {
				t.Fatalf("target = %+v", svc.gotTarget)
			}
			if !reflect.DeepEqual(svc.gotInput.Topics, tc.wantTopics) {
				t.Fatalf("Topics = %#v, want %#v", svc.gotInput.Topics, tc.wantTopics)
			}
			if !reflect.DeepEqual(svc.gotInput.AddLabels, tc.wantAdd) {
				t.Fatalf("AddLabels = %#v, want %#v", svc.gotInput.AddLabels, tc.wantAdd)
			}
			if !reflect.DeepEqual(svc.gotInput.RemoveLabels, tc.wantRemove) {
				t.Fatalf("RemoveLabels = %#v, want %#v", svc.gotInput.RemoveLabels, tc.wantRemove)
			}
		})
	}
}

func TestRepoEditTopicFlagErrors(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "no fields provided",
			args:    []string{"alice.test/demo"},
			wantErr: "provide a repository field to update",
		},
		{
			name:    "explicit empty repository argument does not fall back to cwd",
			args:    []string{"--no-topics", "--", ""},
			wantErr: "expected handle/repo",
		},
		{
			name:    "no-topics false alone does not clear",
			args:    []string{"alice.test/demo", "--no-topics=false"},
			wantErr: "provide a repository field to update",
		},
		{
			name:    "topic conflicts with no-topics",
			args:    []string{"alice.test/demo", "--topic", "go", "--no-topics"},
			wantErr: "cannot combine --no-topics",
		},
		{
			name:    "topic conflicts with add-topic",
			args:    []string{"alice.test/demo", "--topic", "go", "--add-topic", "cli"},
			wantErr: "none of the others can be",
		},
		{
			name:    "topic conflicts with remove-topic",
			args:    []string{"alice.test/demo", "--topic", "go", "--remove-topic", "cli"},
			wantErr: "none of the others can be",
		},
		{
			name:    "topic conflicts with add-label",
			args:    []string{"alice.test/demo", "--topic", "go", "--add-label", "cli"},
			wantErr: "none of the others can be",
		},
		{
			name:    "topic conflicts with remove-label",
			args:    []string{"alice.test/demo", "--topic", "go", "--remove-label", "cli"},
			wantErr: "none of the others can be",
		},
		{
			name:    "no-topics conflicts with add-topic",
			args:    []string{"alice.test/demo", "--no-topics", "--add-topic", "cli"},
			wantErr: "cannot combine --no-topics",
		},
		{
			name:    "no-topics conflicts with remove-topic",
			args:    []string{"alice.test/demo", "--no-topics", "--remove-topic", "cli"},
			wantErr: "cannot combine --no-topics",
		},
		{
			name:    "no-topics conflicts with add-label",
			args:    []string{"alice.test/demo", "--no-topics", "--add-label", "cli"},
			wantErr: "cannot combine --no-topics",
		},
		{
			name:    "no-topics conflicts with remove-label",
			args:    []string{"alice.test/demo", "--no-topics", "--remove-label", "cli"},
			wantErr: "cannot combine --no-topics",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeRepoEditService{}
			command := newRepoEditCommand(svc)
			var stdout, stderr bytes.Buffer
			command.SetOut(&stdout)
			command.SetErr(&stderr)
			command.Flags().Bool("json", false, "")
			command.SetArgs(tc.args)

			err := command.Execute()
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Execute() error = %v, want substring %q", err, tc.wantErr)
			}
			if svc.called {
				t.Fatal("EditRepo should not be called on error")
			}
			if svc.cwdCalled {
				t.Fatal("TargetFromCWD should not be called on error")
			}
		})
	}
}
