package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alyraffauf/tg/atproto"
	"github.com/alyraffauf/tg/tangled"
)

func setupMergeablePull(t *testing.T, title string) (*Service, *testKnot, *map[string]any) {
	t.Helper()
	service, _, origin := migrationService(t)
	now := time.Date(2026, 12, 17, 15, 30, 0, 0, time.UTC)
	service.watchNow = func() time.Time { return now }

	item := ticketList(true).Items[0]
	view := service.appview.(testAppview)
	view.ticket = &item
	var captured map[string]any
	view.mergeHook = func(_ string, input any) {
		captured = input.(map[string]any)
	}
	service.appview = view
	origin.records = map[string]*atproto.GetRecordOutput{
		tangled.IssueCollection + "/3m2zq4c6pmk2a": {
			URI:   item.URI,
			CID:   cidPointer(),
			Value: ticketRecord(title, "", "main"),
		},
	}
	return service, origin, &captured
}

func TestMergePullStylesAndCommitMetadata(t *testing.T) {
	fixedWhen := time.Date(2026, 12, 17, 15, 30, 0, 0, time.UTC)
	explicitWhen := time.Date(2026, 12, 1, 9, 45, 0, 0, time.FixedZone("EST", -5*3600))

	tests := []struct {
		name            string
		title           string
		input           MergePullInput
		wantStyle       string
		wantStyleType   string
		wantCommit      bool
		wantMessage     string
		wantAuthorName  string
		wantAuthorEmail string
		wantAuthorWhen  string
	}{
		{
			name:          "default uses merge commit with PR title message",
			title:         "Add squash support",
			input:         MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a"},
			wantStyle:     "merge",
			wantStyleType: "org.tangled.temp.git.mergeCommit#mergeStyleMerge",
			wantCommit:    true,
			wantMessage:   "Merge pull request #3m2zq4c6pmk2a\n\nAdd squash support",
		},
		{
			name:          "blank title omits second paragraph in default message",
			title:         "   ",
			input:         MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: MergeStyleMerge},
			wantStyle:     "merge",
			wantStyleType: "org.tangled.temp.git.mergeCommit#mergeStyleMerge",
			wantCommit:    true,
			wantMessage:   "Merge pull request #3m2zq4c6pmk2a",
		},
		{
			name:            "merge commit with custom message and auto-timestamped author",
			title:           "Original title",
			input:           MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: MergeStyleMerge, Message: "Custom merge\n\nBody text", Author: &MergeAuthor{Name: "Alice", Email: "alice@example.com"}},
			wantStyle:       "merge",
			wantStyleType:   "org.tangled.temp.git.mergeCommit#mergeStyleMerge",
			wantCommit:      true,
			wantMessage:     "Custom merge\n\nBody text",
			wantAuthorName:  "Alice",
			wantAuthorEmail: "alice@example.com",
			wantAuthorWhen:  fixedWhen.Format(time.RFC3339),
		},
		{
			name:            "squash with custom message and explicit author timestamp",
			title:           "Original title",
			input:           MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: MergeStyleSquash, Message: "feat: squash changes", Author: &MergeAuthor{Name: "Bob", Email: "bob@example.com", When: explicitWhen}},
			wantStyle:       "squash",
			wantStyleType:   "org.tangled.temp.git.mergeCommit#mergeStyleSquash",
			wantCommit:      true,
			wantMessage:     "feat: squash changes",
			wantAuthorName:  "Bob",
			wantAuthorEmail: "bob@example.com",
			wantAuthorWhen:  explicitWhen.UTC().Format(time.RFC3339),
		},
		{
			name:          "squash with blank message falls back to default message",
			title:         "Improve docs",
			input:         MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: MergeStyleSquash, Message: " \t\n "},
			wantStyle:     "squash",
			wantStyleType: "org.tangled.temp.git.mergeCommit#mergeStyleSquash",
			wantCommit:    true,
			wantMessage:   "Merge pull request #3m2zq4c6pmk2a\n\nImprove docs",
		},
		{
			name:          "rebase sends mergeStyleRebase without commit content",
			title:         "Rebase me",
			input:         MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: MergeStyleRebase},
			wantStyle:     "rebase",
			wantStyleType: "org.tangled.temp.git.mergeCommit#mergeStyleRebase",
			wantCommit:    false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			service, _, captured := setupMergeablePull(t, tc.title)
			result, err := service.MergePull(context.Background(), tc.input)
			if err != nil {
				t.Fatalf("MergePull() error = %v", err)
			}
			if !result.Merged || !result.StatusRecorded || result.Style != tc.wantStyle {
				t.Fatalf("result = %+v, want merged+recorded style=%q", result, tc.wantStyle)
			}
			if *captured == nil {
				t.Fatal("Merge() was not called")
			}
			style, ok := (*captured)["style"].(map[string]any)
			if !ok {
				t.Fatalf("style payload = %#v", (*captured)["style"])
			}
			if style["$type"] != tc.wantStyleType {
				t.Fatalf("style.$type = %v, want %q", style["$type"], tc.wantStyleType)
			}
			commit, hasCommit := style["commit"].(map[string]any)
			if hasCommit != tc.wantCommit {
				t.Fatalf("hasCommit = %v, want %v (style=%+v)", hasCommit, tc.wantCommit, style)
			}
			if !tc.wantCommit {
				return
			}
			if commit["message"] != tc.wantMessage {
				t.Fatalf("commit.message = %q, want %q", commit["message"], tc.wantMessage)
			}
			author, hasAuthor := commit["author"].(map[string]string)
			wantAuthor := tc.wantAuthorName != ""
			if hasAuthor != wantAuthor {
				t.Fatalf("hasAuthor = %v, want %v (commit=%+v)", hasAuthor, wantAuthor, commit)
			}
			if wantAuthor {
				if author["name"] != tc.wantAuthorName || author["email"] != tc.wantAuthorEmail || author["when"] != tc.wantAuthorWhen {
					t.Fatalf("commit.author = %+v, want %q <%s> @ %s", author, tc.wantAuthorName, tc.wantAuthorEmail, tc.wantAuthorWhen)
				}
			}
		})
	}
}

func TestMergePullValidationRejectsBeforeNetwork(t *testing.T) {
	tests := []struct {
		name    string
		input   MergePullInput
		wantErr string
	}{
		{
			name:    "unknown style",
			input:   MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: MergeStyle("fast-forward")},
			wantErr: "unsupported merge style",
		},
		{
			name:    "rebase with custom message",
			input:   MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: MergeStyleRebase, Message: "Custom"},
			wantErr: "not supported with rebase",
		},
		{
			name:    "rebase with custom author",
			input:   MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: MergeStyleRebase, Author: &MergeAuthor{Name: "Alice", Email: "alice@example.com"}},
			wantErr: "not supported with rebase",
		},
		{
			name:    "message exceeds lexicon limit",
			input:   MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: MergeStyleSquash, Message: strings.Repeat("a", MaxMergeCommitMessageBytes+1)},
			wantErr: "exceeds 1000000 bytes",
		},
		{
			name:    "message contains NUL byte",
			input:   MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: MergeStyleMerge, Message: "hello\x00world"},
			wantErr: "NUL",
		},
		{
			name:    "author missing email",
			input:   MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: MergeStyleMerge, Author: &MergeAuthor{Name: "Alice"}},
			wantErr: "Name <email>",
		},
		{
			name:    "author contains newline",
			input:   MergePullInput{Target: migrationTarget(), Rkey: "3m2zq4c6pmk2a", Style: MergeStyleSquash, Author: &MergeAuthor{Name: "Alice\nBob", Email: "alice@example.com"}},
			wantErr: "Name <email>",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			service, _, _ := migrationService(t)
			view := service.appview.(testAppview)
			view.getTicketHook = func(string) (*tangled.ListItem, error) {
				t.Fatal("invalid merge input reached the appview")
				return nil, errors.New("unexpected lookup")
			}
			view.mergeHook = func(string, any) {
				t.Fatal("invalid merge input reached merge endpoint")
			}
			service.appview = view

			_, err := service.MergePull(context.Background(), tc.input)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("MergePull() error = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestParseMergeAuthor(t *testing.T) {
	valid := []struct {
		raw       string
		wantName  string
		wantEmail string
	}{
		{"Alice Example <alice@example.com>", "Alice Example", "alice@example.com"},
		{"  Bob  < bob@example.org >  ", "Bob", "bob@example.org"},
	}
	for _, tc := range valid {
		got, err := ParseMergeAuthor(tc.raw)
		if err != nil {
			t.Fatalf("ParseMergeAuthor(%q) error = %v", tc.raw, err)
		}
		if got.Name != tc.wantName || got.Email != tc.wantEmail {
			t.Fatalf("ParseMergeAuthor(%q) = %+v, want %q <%s>", tc.raw, got, tc.wantName, tc.wantEmail)
		}
	}

	invalid := []string{
		"",
		"Alice",
		"<alice@example.com>",
		"Alice <>",
		"Alice <alice@example.com",
		"Alice <alice@example.com> extra",
		"Alice <a<b>@example.com>",
		"Alice\nBob <alice@example.com>",
		"Alice <alice@example.com\n>",
	}
	for _, raw := range invalid {
		if got, err := ParseMergeAuthor(raw); err == nil {
			t.Fatalf("ParseMergeAuthor(%q) = %+v, want error", raw, got)
		}
	}
}
