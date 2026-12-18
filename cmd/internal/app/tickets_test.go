package app

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yuin/goldmark"

	"github.com/alyraffauf/tg/cmd/internal/backend"
	"github.com/alyraffauf/tg/tangled"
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

func TestCheckPullTransition(t *testing.T) {
	for _, test := range []struct {
		current, next string
		allowed       bool
	}{
		{"open", "closed", true},
		{"closed", "open", true},
		{"open", "completed", true},
		{"closed", "completed", false},
		{"completed", "open", false},
		{"completed", "closed", false},
		{"completed", "completed", false},
		{"open", "merged", false},
	} {
		err := checkPullTransition(test.current, test.next)
		if (err == nil) != test.allowed {
			t.Errorf("%s -> %s: err=%v", test.current, test.next, err)
		}
	}
}

func TestCreateRepoRejectsInvalidWebsiteAndTopicsBeforeDependencies(t *testing.T) {
	tooManyTopics := make([]string, 51)
	for i := range tooManyTopics {
		tooManyTopics[i] = fmt.Sprintf("topic-%02d", i)
	}

	cases := []struct {
		name  string
		input CreateRepoInput
	}{
		{name: "blank website", input: CreateRepoInput{Name: "demo", Website: "   "}},
		{name: "website missing scheme", input: CreateRepoInput{Name: "demo", Website: "example.com"}},
		{name: "https missing host", input: CreateRepoInput{Name: "demo", Website: "https://"}},
		{name: "https port only missing host", input: CreateRepoInput{Name: "demo", Website: "https://:443"}},
		{name: "http missing host", input: CreateRepoInput{Name: "demo", Website: "http:///path"}},
		{name: "website with whitespace", input: CreateRepoInput{Name: "demo", Website: "https://example.com/my repo"}},
		{name: "website with invalid port", input: CreateRepoInput{Name: "demo", Website: "https://example.com:notaport"}},
		{name: "website with out-of-range port", input: CreateRepoInput{Name: "demo", Website: "https://example.com:65536"}},
		{name: "website with invalid UTF-8", input: CreateRepoInput{Name: "demo", Website: "https://example.com/\xff"}},
		{name: "empty topic", input: CreateRepoInput{Name: "demo", Topics: []string{""}}},
		{name: "blank topic", input: CreateRepoInput{Name: "demo", Topics: []string{"go", "   "}}},
		{name: "topic with invalid UTF-8", input: CreateRepoInput{Name: "demo", Topics: []string{"bad\xfftopic"}}},
		{name: "topic with 17 invalid UTF-8 bytes", input: CreateRepoInput{Name: "demo", Topics: []string{strings.Repeat("\xff", 17)}}},
		{name: "topic over 50 ASCII bytes", input: CreateRepoInput{Name: "demo", Topics: []string{strings.Repeat("a", 51)}}},
		{name: "topic over 50 UTF-8 bytes", input: CreateRepoInput{Name: "demo", Topics: []string{strings.Repeat("é", 26)}}},
		{name: "more than 50 topics", input: CreateRepoInput{Name: "demo", Topics: tooManyTopics}},
	}

	service := &Service{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := service.CreateRepo(context.Background(), tc.input); err == nil {
				t.Fatalf("CreateRepo(%+v) succeeded, want validation error", tc.input)
			}
		})
	}
}

func TestRepoSourceFromManifestStripsCredentials(t *testing.T) {
	got := repoSourceFromManifest(&tangled.ManifestSource{
		Type: "org.tangled.repo.defs#sourceExternal",
		URI:  "https://" + "upload-tok:pw" + "@knot.example/did:plc:repo.git",
	})
	if got == nil || got.Kind != "external" || got.URL != "https://knot.example/did:plc:repo.git" {
		t.Fatalf("source = %+v", got)
	}
	gotUserOnly := repoSourceFromManifest(&tangled.ManifestSource{
		Type: "org.tangled.repo.defs#sourceExternal",
		URI:  "https://" + "upload-tok" + "@knot.example/did:plc:repo.git",
	})
	if gotUserOnly == nil || gotUserOnly.URL != "https://knot.example/did:plc:repo.git" {
		t.Fatalf("user-only source = %+v", gotUserOnly)
	}
}

func TestLocalMarkdownImages(t *testing.T) {
	body := "Before ![screen](./screen.png \"title\") after.\n\n![ref][shot]\n\n[shot]: <other image.png>\n\n`![code](missing.png)`\n\n```md\n![example](missing.png)\n```\n\n![web](https://example.com/x.png)\n![existing](/blob/bafkexample)\n"
	images := localMarkdownImages(body)
	if len(images) != 2 {
		t.Fatalf("images = %+v", images)
	}
	if images[0].destination != "./screen.png" || images[0].title != "title" || images[1].destination != "other image.png" {
		t.Fatalf("images = %+v", images)
	}
	if body[images[0].start:images[0].end] != "(./screen.png \"title\")" || body[images[1].start:images[1].end] != "[shot]" {
		t.Fatalf("wrong image source spans: %+v", images)
	}
}

func TestReadMarkdownImageRejectsOversizedAndNonImageFiles(t *testing.T) {
	for _, data := range [][]byte{[]byte("plain text"), make([]byte, MaxMarkdownImageBytes+1)} {
		path := filepath.Join(t.TempDir(), "image.png")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := readMarkdownImage(path); err == nil {
			t.Fatal("expected invalid image error")
		}
	}
}

func FuzzMarkdownImageSpans(f *testing.F) {
	for _, body := range []string{"![x](x.png)", "![x][ref]\n\n[ref]: x.png", "![x](\n x.png\n)", "![outer ![inner](i.png)](o.png)", "![x]\n\n[x]: x.png"} {
		f.Add(body)
	}
	f.Fuzz(func(t *testing.T, body string) {
		cursor := 0
		for _, image := range localMarkdownImages(body) {
			if image.start < cursor || image.end < image.start || image.end > len(body) {
				t.Fatalf("invalid source span %+v in %q", image, body)
			}
			cursor = image.end
		}
	})
}

func TestLocalMarkdownImageEscapedPaths(t *testing.T) {
	images := localMarkdownImages(`![x](screen\(1\).png) ![y](<other%20image.png>) ![z](a&amp;b.png)`)
	expected := []string{"screen(1).png", "other image.png", "a&b.png"}
	if len(images) != len(expected) {
		t.Fatalf("images = %+v", images)
	}
	for i, want := range expected {
		if images[i].destination != want {
			t.Fatalf("destination = %q, want %q", images[i].destination, want)
		}
	}
}

func TestMarkdownImageTitleEscapes(t *testing.T) {
	for _, title := range []string{`a\"b`, `a\\b`, `a\*b`, `a\&quot;b`, `a&quot;b`, `a"b`} {
		var original, rewritten bytes.Buffer
		source := "![x](image.png '" + title + "')"
		if err := goldmark.Convert([]byte(source), &original); err != nil {
			t.Fatal(err)
		}
		images := localMarkdownImages(source)
		if len(images) != 1 {
			t.Fatalf("images = %+v", images)
		}
		replacement := source[:images[0].start] + `(image.png "` + quoteMarkdownImageTitle(images[0].title) + `")`
		if err := goldmark.Convert([]byte(replacement), &rewritten); err != nil {
			t.Fatal(err)
		}
		if original.String() != rewritten.String() {
			t.Fatalf("title changed for %q: %s -> %s", title, &original, &rewritten)
		}
	}
}

func FuzzMarkdownImageTitles(f *testing.F) {
	for _, title := range []string{`a\"b`, `a\\b`, `a\&amp;b`, `a\&#34;b`, `a"b`, "a\nb"} {
		f.Add(title)
	}
	f.Fuzz(func(t *testing.T, title string) {
		source := "![x](image.png '" + title + "')"
		images := localMarkdownImages(source)
		if len(images) != 1 || images[0].end != len(source) {
			return
		}
		replacement := source[:images[0].start] + `(image.png "` + quoteMarkdownImageTitle(images[0].title) + `")`
		var original, rewritten bytes.Buffer
		if err := goldmark.Convert([]byte(source), &original); err != nil {
			t.Fatal(err)
		}
		if err := goldmark.Convert([]byte(replacement), &rewritten); err != nil {
			t.Fatal(err)
		}
		if original.String() != rewritten.String() {
			t.Fatalf("render changed for %q: %s -> %s", source, &original, &rewritten)
		}
	})
}

func TestDeriveLabelKey(t *testing.T) {
	tests := []struct {
		name    string
		want    string
		wantErr bool
	}{
		{name: "bug", want: "bug"},
		{name: "Needs Review", want: "needs-review"},
		{name: "area:cli", want: "area-cli"},
		{name: "  needs: review!! ", want: "needs-review"},
		{name: "v1.2_rc~x", want: "v1.2_rc~x"},
		{name: "C++ 20", want: "c-20"},
		{name: strings.Repeat("a", 70), want: strings.Repeat("a", 64)},
		{name: strings.Repeat("a", 63) + " b", want: strings.Repeat("a", 63)},
		{name: "🔥", wantErr: true},
		{name: ".", wantErr: true},
		{name: "..", wantErr: true},
		{name: "!!!", wantErr: true},
		{name: "   ", wantErr: true},
	}
	for _, test := range tests {
		got, err := DeriveLabelKey(test.name)
		if (err != nil) != test.wantErr {
			t.Fatalf("DeriveLabelKey(%q) err=%v, wantErr=%v", test.name, err, test.wantErr)
		}
		if got != test.want {
			t.Fatalf("DeriveLabelKey(%q) = %q, want %q", test.name, got, test.want)
		}
	}
}

func TestValidateLabelNameKeyAndColor(t *testing.T) {
	if err := validateLabelName(""); err == nil {
		t.Fatal("accepted empty name")
	}
	if err := validateLabelName("   "); err == nil {
		t.Fatal("accepted whitespace-only name")
	}
	if err := validateLabelName(strings.Repeat("a", 65)); err == nil {
		t.Fatal("accepted 65-character name")
	}
	if err := validateLabelName(strings.Repeat("a", 64)); err != nil {
		t.Fatalf("rejected 64-character name: %v", err)
	}

	for _, validKey := range []string{"bug", "area:cli", "good-first_issue.2~x"} {
		if err := validateLabelKey(validKey); err != nil {
			t.Fatalf("validateLabelKey(%q) unexpected error: %v", validKey, err)
		}
	}
	for _, invalidKey := range []string{"", ".", "..", "has space", "bad/key", "did:plc:aaaabbbbccccddddeeeeffff", "did:web:example.com", strings.Repeat("k", 65)} {
		if err := validateLabelKey(invalidKey); err == nil {
			t.Fatalf("validateLabelKey(%q) accepted invalid key", invalidKey)
		}
	}

	colorTests := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{raw: "a855f7", want: "#A855F7"},
		{raw: "#a855f7", want: "#A855F7"},
		{raw: " #a5f ", want: "#A5F"},
		{raw: "a5f8", want: "#A5F8"},
		{raw: "#11223344", want: "#11223344"},
		{raw: "red", wantErr: true},
		{raw: "#12", wantErr: true},
		{raw: "#12345", wantErr: true},
		{raw: "#gggggg", wantErr: true},
	}
	for _, test := range colorTests {
		got, err := normalizeLabelColor(test.raw)
		if (err != nil) != test.wantErr {
			t.Fatalf("normalizeLabelColor(%q) err=%v, wantErr=%v", test.raw, err, test.wantErr)
		}
		if got != test.want {
			t.Fatalf("normalizeLabelColor(%q) = %q, want %q", test.raw, got, test.want)
		}
	}
}

func TestParseCommentRef(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		wantRkey   string
		wantTarget *backend.Target
		wantErr    bool
	}{
		{
			name:     "bare record key",
			input:    "3mqpvxpmhny22",
			wantRkey: "3mqpvxpmhny22",
		},
		{
			name:       "AT-URI",
			input:      "at://did:plc:repo/org.tangled.feed.comment/3mqpvxpmhny22",
			wantRkey:   "3mqpvxpmhny22",
			wantTarget: &backend.Target{RepoDID: "did:plc:repo"},
		},
		{
			name:       "issue web URL",
			input:      "https://tangled.org/alice.example/core/issues/42#comment-3mqpvxpmhny22",
			wantRkey:   "3mqpvxpmhny22",
			wantTarget: &backend.Target{Handle: "alice.example", Repo: "core"},
		},
		{
			name:       "pull web URL with leading at-sign",
			input:      "https://tangled.org/@alice.example/core/pulls/7#comment-3mqpvxpmhny22",
			wantRkey:   "3mqpvxpmhny22",
			wantTarget: &backend.Target{Handle: "alice.example", Repo: "core"},
		},
		{
			name:       "pull web URL with latest suffix",
			input:      "https://tangled.org/tangled.org/core/pulls/4938/latest#comment-3mqpvxpmhny22",
			wantRkey:   "3mqpvxpmhny22",
			wantTarget: &backend.Target{Handle: "tangled.org", Repo: "core"},
		},
		{name: "empty", input: "   ", wantErr: true},
		{name: "wrong collection AT-URI", input: "at://did:plc:repo/org.tangled.track.ticket/42", wantErr: true},
		{name: "handle authority AT-URI", input: "at://alice.example/org.tangled.feed.comment/c1", wantErr: true},
		{name: "URL missing fragment", input: "https://tangled.org/alice.example/core/issues/42", wantErr: true},
		{name: "URL wrong path", input: "https://tangled.org/alice.example/core/commits/abc#comment-c1", wantErr: true},
		{name: "invalid rkey with slash", input: "foo/bar", wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := ParseCommentRef(test.input)
			if (err != nil) != test.wantErr {
				t.Fatalf("ParseCommentRef(%q) err = %v, wantErr %v", test.input, err, test.wantErr)
			}
			if test.wantErr {
				return
			}
			if got.Rkey != test.wantRkey {
				t.Fatalf("Rkey = %q, want %q", got.Rkey, test.wantRkey)
			}
			if (got.Target == nil) != (test.wantTarget == nil) {
				t.Fatalf("Target = %+v, want %+v", got.Target, test.wantTarget)
			}
			if got.Target != nil && *got.Target != *test.wantTarget {
				t.Fatalf("Target = %+v, want %+v", *got.Target, *test.wantTarget)
			}
		})
	}
}

func TestParseReaction(t *testing.T) {
	tests := []struct {
		input string
		want  string
		ok    bool
	}{
		{"👍", "👍", true},
		{"thumbs_up", "👍", true},
		{"THUMBS_UP", "👍", true},
		{"thumbs-up", "👍", true},
		{"+1", "👍", true},
		{"👎", "👎", true},
		{"thumbs_down", "👎", true},
		{"thumbs-down", "👎", true},
		{"-1", "👎", true},
		{"😆", "😆", true},
		{"laugh", "😆", true},
		{"🎉", "🎉", true},
		{"hooray", "🎉", true},
		{"tada", "🎉", true},
		{"🫤", "🫤", true},
		{"confused", "🫤", true},
		{"❤️", "❤️", true},
		{"❤", "❤️", true},
		{" heart ", "❤️", true},
		{"🚀", "🚀", true},
		{"rocket", "🚀", true},
		{"👀", "👀", true},
		{"eyes", "👀", true},
		{"", "", false},
		{"🔥", "", false},
		{"🚀🚀", "", false},
		{"party", "", false},
	}

	for _, test := range tests {
		got, err := ParseReaction(test.input)
		if (err == nil) != test.ok {
			t.Errorf("ParseReaction(%q) err = %v, want ok=%v", test.input, err, test.ok)
			continue
		}
		if got != test.want {
			t.Errorf("ParseReaction(%q) = %q, want %q", test.input, got, test.want)
		}
	}
}
