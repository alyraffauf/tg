package app

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/gitutil"
)

func TestSplitCommitMessage(t *testing.T) {
	tests := []struct {
		name      string
		message   string
		wantTitle string
		wantBody  string
	}{
		{
			name:      "subject only",
			message:   "Add --fill flag\n",
			wantTitle: "Add --fill flag",
			wantBody:  "",
		},
		{
			name:      "subject and body",
			message:   "Add --fill flag\n\nFirst paragraph.\n\nSecond paragraph.\n",
			wantTitle: "Add --fill flag",
			wantBody:  "First paragraph.\n\nSecond paragraph.",
		},
		{
			name:      "no blank line between subject and body",
			message:   "First line\nSecond line\n",
			wantTitle: "First line",
			wantBody:  "Second line",
		},
		{
			name:      "preserves first body line indentation",
			message:   "Add example\n\n    indented line\n    second line\n\n",
			wantTitle: "Add example",
			wantBody:  "    indented line\n    second line",
		},
		{
			name:      "normalizes crlf",
			message:   "Subject\r\n\r\nLine 1\r\nLine 2\r\n",
			wantTitle: "Subject",
			wantBody:  "Line 1\nLine 2",
		},
		{
			name:      "skips leading blank lines",
			message:   "\n  \n  Subject line  \n\n  \nBody line\n  \n",
			wantTitle: "Subject line",
			wantBody:  "Body line",
		},
		{
			name:      "empty message",
			message:   "\n  \t \n",
			wantTitle: "",
			wantBody:  "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotTitle, gotBody := splitCommitMessage(tt.message)
			if gotTitle != tt.wantTitle || gotBody != tt.wantBody {
				t.Fatalf("splitCommitMessage(%q) = (%q, %q), want (%q, %q)", tt.message, gotTitle, gotBody, tt.wantTitle, tt.wantBody)
			}
		})
	}
}

func TestCreatePullFill(t *testing.T) {
	tests := []struct {
		name             string
		input            CreatePullInput
		commitMessage    string
		commitMessageErr error
		wantTitle        string
		wantBody         string
		wantHasBody      bool
		wantMsgCalls     int
		wantErrContain   string
	}{
		{
			name:          "populates title and body from last commit",
			input:         CreatePullInput{Target: migrationTarget(), Fill: true},
			commitMessage: "Add --fill\n\nDetails from the commit.\n",
			wantTitle:     "Add --fill",
			wantBody:      "Details from the commit.",
			wantHasBody:   true,
			wantMsgCalls:  1,
		},
		{
			name:          "subject only commit omits body",
			input:         CreatePullInput{Target: migrationTarget(), Fill: true},
			commitMessage: "Add --fill\n",
			wantTitle:     "Add --fill",
			wantHasBody:   false,
			wantMsgCalls:  1,
		},
		{
			name:          "explicit title overrides commit subject while keeping commit body",
			input:         CreatePullInput{Target: migrationTarget(), Fill: true, Title: "Custom title", TitleSet: true},
			commitMessage: "Commit subject\n\nCommit body.\n",
			wantTitle:     "Custom title",
			wantBody:      "Commit body.",
			wantHasBody:   true,
			wantMsgCalls:  1,
		},
		{
			name:          "explicit body overrides commit body while keeping commit subject",
			input:         CreatePullInput{Target: migrationTarget(), Fill: true, Body: "Custom body", BodySet: true},
			commitMessage: "Commit subject\n\nCommit body.\n",
			wantTitle:     "Commit subject",
			wantBody:      "Custom body",
			wantHasBody:   true,
			wantMsgCalls:  1,
		},
		{
			name:          "explicit empty body suppresses commit body",
			input:         CreatePullInput{Target: migrationTarget(), Fill: true, Body: "", BodySet: true},
			commitMessage: "Commit subject\n\nCommit body.\n",
			wantTitle:     "Commit subject",
			wantHasBody:   false,
			wantMsgCalls:  1,
		},
		{
			name:          "explicit title and body skip reading commit message",
			input:         CreatePullInput{Target: migrationTarget(), Fill: true, Title: "Custom title", TitleSet: true, Body: "Custom body", BodySet: true},
			commitMessage: "Unused\n\nUnused.\n",
			wantTitle:     "Custom title",
			wantBody:      "Custom body",
			wantHasBody:   true,
			wantMsgCalls:  0,
		},
		{
			name:           "explicit blank title fails fast",
			input:          CreatePullInput{Target: migrationTarget(), Fill: true, Title: "   ", TitleSet: true},
			commitMessage:  "Commit subject\n",
			wantErrContain: "title must not be empty",
		},
		{
			name:           "empty commit message without title fails without writing",
			input:          CreatePullInput{Target: migrationTarget(), Fill: true},
			commitMessage:  "\n  \n",
			wantMsgCalls:   1,
			wantErrContain: "last commit message is empty",
		},
		{
			name:             "commit message read failure aborts without writing",
			input:            CreatePullInput{Target: migrationTarget(), Fill: true},
			commitMessageErr: errors.New("git show failed"),
			wantMsgCalls:     1,
			wantErrContain:   "git show failed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service, _, origin := migrationService(t)
			git := service.git.(*testGit)
			git.commitMessage = tt.commitMessage
			git.commitMessageErr = tt.commitMessageErr

			result, err := service.CreatePull(t.Context(), tt.input)
			if tt.wantErrContain != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErrContain) {
					t.Fatalf("CreatePull() error = %v, want containing %q", err, tt.wantErrContain)
				}
				if len(origin.procedureMethods) != 0 {
					t.Fatalf("CreatePull() wrote on error: %v", origin.procedureMethods)
				}
				if len(git.commitMessageCalls) != tt.wantMsgCalls {
					t.Fatalf("CommitMessage calls = %d, want %d", len(git.commitMessageCalls), tt.wantMsgCalls)
				}
				return
			}
			if err != nil {
				t.Fatalf("CreatePull() error = %v", err)
			}
			if len(git.commitMessageCalls) != tt.wantMsgCalls {
				t.Fatalf("CommitMessage calls = %d, want %d", len(git.commitMessageCalls), tt.wantMsgCalls)
			}
			if result.Title != tt.wantTitle {
				t.Fatalf("result.Title = %q, want %q", result.Title, tt.wantTitle)
			}
			record := origin.procedureInputs[0]["record"].(map[string]any)
			titleField := record["title"].(map[string]any)["text"].(string)
			if titleField != tt.wantTitle {
				t.Fatalf("record title = %q, want %q", titleField, tt.wantTitle)
			}
			rawBody, hasBody := record["body"]
			if hasBody != tt.wantHasBody {
				t.Fatalf("record has body = %v (%v), want %v", hasBody, rawBody, tt.wantHasBody)
			}
			if tt.wantHasBody {
				bodyField := rawBody.(map[string]any)["text"].(string)
				if bodyField != tt.wantBody {
					t.Fatalf("record body = %q, want %q", bodyField, tt.wantBody)
				}
			}
		})
	}
}

func TestCreatePullFillUsesSelectedHeadCommit(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		//nolint:gosec // test helper invokes git with fixed arguments inside t.TempDir().
		command := exec.CommandContext(t.Context(), "git", args...)
		command.Dir = dir
		command.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	git("init", "--template=", "-b", "main")
	git("config", "user.name", "Test")
	git("config", "user.email", "test@example.com")
	git("commit", "--allow-empty", "-m", "base commit")
	baseTip := git("rev-parse", "HEAD")
	git("remote", "add", "origin", "https://tangled.org/owner.test/example")
	git("update-ref", "refs/remotes/origin/main", baseTip)
	git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")

	git("switch", "-c", "feature")
	git("commit", "--allow-empty", "-m", "first feature commit")
	git("commit", "--allow-empty", "-m", "Feature tip title\n\nBody from tip commit.")
	featureTip := git("rev-parse", "HEAD")

	git("switch", "main")
	git("commit", "--allow-empty", "-m", "unrelated local main commit")

	service, _, origin := migrationService(t)
	service.git = gitutil.NewClient(io.Discard, io.Discard)
	view := service.appview.(testAppview)
	view.refs = map[string]map[string]string{
		"did:plc:repo": {
			"refs/heads/main":    baseTip,
			"refs/heads/feature": featureTip,
		},
	}
	service.appview = view

	result, err := service.CreatePull(t.Context(), CreatePullInput{
		RepoDir: dir,
		Target:  migrationTarget(),
		Head:    "feature",
		Fill:    true,
	})
	if err != nil {
		t.Fatalf("CreatePull() error = %v", err)
	}
	if result.Title != "Feature tip title" {
		t.Fatalf("result.Title = %q, want %q", result.Title, "Feature tip title")
	}
	record := origin.procedureInputs[0]["record"].(map[string]any)
	if got := record["body"].(map[string]any)["text"].(string); got != "Body from tip commit." {
		t.Fatalf("record body = %q, want %q", got, "Body from tip commit.")
	}
}

func TestCreatePullFillDoesNotUploadLocalImagesFromCommitBody(t *testing.T) {
	parentDir := t.TempDir()
	childDir := filepath.Join(parentDir, "nested")
	if err := os.Mkdir(childDir, 0o700); err != nil {
		t.Fatal(err)
	}
	absImage := filepath.Join(parentDir, "secret.png")
	if err := os.WriteFile(absImage, []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}
	localImage := filepath.Join(childDir, "local.png")
	if err := os.WriteFile(localImage, []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}

	commitBody := fmt.Sprintf("Abs ![abs](%s)\nParent ![parent](../secret.png)\nLocal ![local](local.png)\nMissing ![missing](does-not-exist.png)", absImage)
	commitMessage := "Untrusted commit\n\n" + commitBody + "\n"

	tests := []struct {
		name      string
		input     CreatePullInput
		wantTitle string
	}{
		{
			name:      "fill alone",
			input:     CreatePullInput{Target: migrationTarget(), ImageDir: childDir, Fill: true},
			wantTitle: "Untrusted commit",
		},
		{
			name:      "fill with explicit title",
			input:     CreatePullInput{Target: migrationTarget(), ImageDir: childDir, Fill: true, Title: "Explicit title", TitleSet: true},
			wantTitle: "Explicit title",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service, _, origin := migrationService(t)
			git := service.git.(*testGit)
			git.commitMessage = commitMessage

			result, err := service.CreatePull(t.Context(), tt.input)
			if err != nil {
				t.Fatalf("CreatePull() error = %v", err)
			}
			if result.Title != tt.wantTitle {
				t.Fatalf("result.Title = %q, want %q", result.Title, tt.wantTitle)
			}
			if origin.uploadCalls != 0 {
				t.Fatalf("uploadCalls = %d, want 0", origin.uploadCalls)
			}
			record := origin.procedureInputs[0]["record"].(map[string]any)
			body := record["body"].(map[string]any)
			if got := body["text"].(string); got != commitBody {
				t.Fatalf("record body = %q, want %q", got, commitBody)
			}
			if blobs, hasBlobs := body["blobs"]; hasBlobs {
				t.Fatalf("unexpected uploaded blobs on commit-derived body: %v", blobs)
			}
		})
	}
}

func TestCreatePullFillUploadsLocalImagesFromExplicitBody(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "screen.png"), []byte("\x89PNG\r\n\x1a\nimage"), 0o600); err != nil {
		t.Fatal(err)
	}

	service, _, origin := migrationService(t)
	git := service.git.(*testGit)
	git.commitMessage = "Commit title\n\nCommit body that is overridden.\n"

	result, err := service.CreatePull(t.Context(), CreatePullInput{
		Target:   migrationTarget(),
		ImageDir: dir,
		Fill:     true,
		Body:     "Explicit ![screen](screen.png)",
		BodySet:  true,
	})
	if err != nil {
		t.Fatalf("CreatePull() error = %v", err)
	}
	if result.Title != "Commit title" {
		t.Fatalf("result.Title = %q, want %q", result.Title, "Commit title")
	}
	if origin.uploadCalls != 1 {
		t.Fatalf("uploadCalls = %d, want 1", origin.uploadCalls)
	}
	record := origin.procedureInputs[0]["record"].(map[string]any)
	bodyText := record["body"].(map[string]any)["text"].(string)
	if !strings.Contains(bodyText, "https://tangled.org/blob/") || strings.Contains(bodyText, "(screen.png)") {
		t.Fatalf("record body = %q, want rewritten uploaded image URL", bodyText)
	}
}
