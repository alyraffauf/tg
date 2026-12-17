package app

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/tangled"
)

func TestEditRepoTopicsReplaceClearAndIncremental(t *testing.T) {
	emptyTopics := []string{}
	var nilTopics []string
	replaceTopics := []string{" cli ", "go", "cli", "atproto"}
	description := "Updated"

	tests := []struct {
		name        string
		initial     []any
		input       EditRepoInput
		wantPresent bool
		wantTopics  []string
		wantDesc    string
	}{
		{
			name:        "replace existing topics preserving order and deduplicating",
			initial:     []any{"old", "legacy"},
			input:       EditRepoInput{Topics: &replaceTopics},
			wantPresent: true,
			wantTopics:  []string{"cli", "go", "atproto"},
		},
		{
			name:        "clear all topics with non-nil empty slice",
			initial:     []any{"go", "cli"},
			input:       EditRepoInput{Topics: &emptyTopics},
			wantPresent: false,
		},
		{
			name:        "clear all topics with pointer to nil slice",
			initial:     []any{"go"},
			input:       EditRepoInput{Topics: &nilTopics},
			wantPresent: false,
		},
		{
			name:        "clear topics when manifest has none",
			initial:     nil,
			input:       EditRepoInput{Topics: &emptyTopics},
			wantPresent: false,
		},
		{
			name:        "clear topics alongside other metadata edit",
			initial:     []any{"go", "cli"},
			input:       EditRepoInput{Description: &description, Topics: &emptyTopics},
			wantPresent: false,
			wantDesc:    "Updated",
		},
		{
			name:        "removing last topic omits topics field",
			initial:     []any{"go"},
			input:       EditRepoInput{RemoveLabels: []string{"go"}},
			wantPresent: false,
		},
		{
			name:        "incremental add and remove preserves order and exact stored topics",
			initial:     []any{" go ", "go", "old", "cli"},
			input:       EditRepoInput{AddLabels: []string{"atproto", "go", "tangled"}, RemoveLabels: []string{"old"}},
			wantPresent: true,
			wantTopics:  []string{" go ", "go", "cli", "atproto", "tangled"},
		},
		{
			name:        "incremental remove matches exact string without rewriting spaced stored topic",
			initial:     []any{" go ", "go"},
			input:       EditRepoInput{RemoveLabels: []string{"go"}},
			wantPresent: true,
			wantTopics:  []string{" go "},
		},
		{
			name:        "incremental remove can remove exact spaced stored topic",
			initial:     []any{" go ", "go"},
			input:       EditRepoInput{RemoveLabels: []string{" go "}},
			wantPresent: true,
			wantTopics:  []string{"go"},
		},
		{
			name:        "incremental add then remove removes matching topic",
			initial:     []any{"cli"},
			input:       EditRepoInput{AddLabels: []string{"go"}, RemoveLabels: []string{"go"}},
			wantPresent: true,
			wantTopics:  []string{"cli"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			service, _, origin := migrationService(t)
			record := manifestValue()
			if tc.initial != nil {
				record["topics"] = tc.initial
			}
			origin.records = map[string]*atproto.GetRecordOutput{
				tangled.RepoCollection + "/self": {CID: cidPointer(), Value: record},
			}

			result, err := service.EditRepo(context.Background(), migrationTarget(), tc.input)
			if err != nil {
				t.Fatalf("EditRepo() error = %v", err)
			}
			if result.URI == "" {
				t.Fatal("EditRepo() returned empty URI")
			}
			if len(origin.procedureInputs) != 1 {
				t.Fatalf("procedureInputs = %d, want 1", len(origin.procedureInputs))
			}
			saved := origin.procedureInputs[0]["record"].(map[string]any)
			got, exists := saved["topics"]
			if exists != tc.wantPresent {
				t.Fatalf("saved topics present = %v (value=%#v), want %v", exists, got, tc.wantPresent)
			}
			if tc.wantPresent {
				want := make([]any, len(tc.wantTopics))
				for i, topic := range tc.wantTopics {
					want[i] = topic
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("saved topics = %#v, want %#v", got, want)
				}
			}
			if tc.wantDesc != "" && saved["description"] != tc.wantDesc {
				t.Fatalf("saved description = %#v, want %q", saved["description"], tc.wantDesc)
			}
		})
	}
}

func TestEditRepoTopicsValidation(t *testing.T) {
	emptyTopics := []string{}
	replaceTopics := []string{"go"}
	blankTopic := []string{"   "}
	mixedBlankTopic := []string{"go", ""}
	tooLongASCII := []string{strings.Repeat("a", maxTopicBytes+1)}
	tooLongUTF8 := []string{strings.Repeat("é", maxTopicBytes/2+1)}
	exactUTF8 := []string{strings.Repeat("é", maxTopicBytes/2)}
	invalidUTF8 := []string{strings.Repeat("a", maxTopicBytes-1) + "\xff"}

	fiftyOneTopics := make([]string, maxRepoTopics+1)
	for i := range fiftyOneTopics {
		fiftyOneTopics[i] = fmt.Sprintf("topic-%02d", i)
	}
	fiftyWithDuplicates := make([]string, 0, maxRepoTopics+2)
	for i := range maxRepoTopics {
		fiftyWithDuplicates = append(fiftyWithDuplicates, fmt.Sprintf("topic-%02d", i))
	}
	fiftyWithDuplicates = append(fiftyWithDuplicates, "topic-00", "topic-01")

	t.Run("validation errors before write", func(t *testing.T) {
		tests := []struct {
			name    string
			input   EditRepoInput
			wantErr string
		}{
			{
				name:    "replace combined with add",
				input:   EditRepoInput{Topics: &replaceTopics, AddLabels: []string{"cli"}},
				wantErr: "cannot combine",
			},
			{
				name:    "replace combined with remove",
				input:   EditRepoInput{Topics: &replaceTopics, RemoveLabels: []string{"cli"}},
				wantErr: "cannot combine",
			},
			{
				name:    "clear combined with add",
				input:   EditRepoInput{Topics: &emptyTopics, AddLabels: []string{"cli"}},
				wantErr: "cannot combine",
			},
			{
				name:    "clear combined with remove",
				input:   EditRepoInput{Topics: &emptyTopics, RemoveLabels: []string{"cli"}},
				wantErr: "cannot combine",
			},
			{
				name:    "blank replace topic",
				input:   EditRepoInput{Topics: &blankTopic},
				wantErr: "topic cannot be empty",
			},
			{
				name:    "empty element in replace topics",
				input:   EditRepoInput{Topics: &mixedBlankTopic},
				wantErr: "topic cannot be empty",
			},
			{
				name:    "blank add topic",
				input:   EditRepoInput{AddLabels: []string{" "}},
				wantErr: "topic cannot be empty",
			},
			{
				name:    "invalid utf8 topic on replace",
				input:   EditRepoInput{Topics: &invalidUTF8},
				wantErr: "valid UTF-8",
			},
			{
				name:    "invalid utf8 topic on add",
				input:   EditRepoInput{AddLabels: invalidUTF8},
				wantErr: "valid UTF-8",
			},
			{
				name:    "ascii topic over 50 bytes",
				input:   EditRepoInput{Topics: &tooLongASCII},
				wantErr: "exceeds 50 bytes",
			},
			{
				name:    "multibyte utf8 topic over 50 bytes",
				input:   EditRepoInput{Topics: &tooLongUTF8},
				wantErr: "exceeds 50 bytes",
			},
			{
				name:    "more than 50 unique topics on replace",
				input:   EditRepoInput{Topics: &fiftyOneTopics},
				wantErr: "more than 50 topics",
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				service, _, origin := migrationService(t)
				_, err := service.EditRepo(context.Background(), migrationTarget(), tc.input)
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("EditRepo() error = %v, want substring %q", err, tc.wantErr)
				}
				if len(origin.procedureInputs) != 0 {
					t.Fatalf("unexpected write on validation error: %+v", origin.procedureInputs)
				}
			})
		}
	})

	t.Run("exact byte and count boundaries succeed", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			topics []string
			want   int
		}{
			{"50 utf8 bytes", exactUTF8, 1},
			{"50 unique topics after deduplication", fiftyWithDuplicates, maxRepoTopics},
		} {
			t.Run(tc.name, func(t *testing.T) {
				service, _, origin := migrationService(t)
				origin.records = map[string]*atproto.GetRecordOutput{
					tangled.RepoCollection + "/self": {CID: cidPointer(), Value: manifestValue()},
				}
				topics := append([]string(nil), tc.topics...)
				if _, err := service.EditRepo(context.Background(), migrationTarget(), EditRepoInput{Topics: &topics}); err != nil {
					t.Fatalf("EditRepo() error = %v", err)
				}
				saved, ok := origin.procedureInputs[0]["record"].(map[string]any)["topics"].([]any)
				if !ok || len(saved) != tc.want {
					t.Fatalf("saved topics = %#v, want len %d", origin.procedureInputs[0]["record"].(map[string]any)["topics"], tc.want)
				}
			})
		}
	})

	t.Run("incremental add of 51 topics with 1 removed succeeds at 50 final topics", func(t *testing.T) {
		service, _, origin := migrationService(t)
		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": {CID: cidPointer(), Value: manifestValue()},
		}

		if _, err := service.EditRepo(context.Background(), migrationTarget(), EditRepoInput{
			AddLabels:    fiftyOneTopics,
			RemoveLabels: []string{"topic-00"},
		}); err != nil {
			t.Fatalf("EditRepo() error = %v", err)
		}
		saved, ok := origin.procedureInputs[0]["record"].(map[string]any)["topics"].([]any)
		if !ok || len(saved) != maxRepoTopics {
			t.Fatalf("saved topics = %#v, want len %d", origin.procedureInputs[0]["record"].(map[string]any)["topics"], maxRepoTopics)
		}
	})

	t.Run("incremental add exceeding 50 total topics aborts before putRecord", func(t *testing.T) {
		service, _, origin := migrationService(t)
		record := manifestValue()
		existing := make([]any, maxRepoTopics)
		for i := range existing {
			existing[i] = fmt.Sprintf("existing-%02d", i)
		}
		record["topics"] = existing
		origin.records = map[string]*atproto.GetRecordOutput{
			tangled.RepoCollection + "/self": {CID: cidPointer(), Value: record},
		}

		_, err := service.EditRepo(context.Background(), migrationTarget(), EditRepoInput{AddLabels: []string{"overflow"}})
		if err == nil || !strings.Contains(err.Error(), "more than 50 topics") {
			t.Fatalf("EditRepo() error = %v, want max topics error", err)
		}
		if len(origin.procedureInputs) != 0 {
			t.Fatalf("unexpected putRecord when topic limit exceeded: %+v", origin.procedureInputs)
		}
	})
}
