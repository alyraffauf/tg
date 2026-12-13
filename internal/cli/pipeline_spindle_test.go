package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/alyraffauf/tg/internal/app"
)

func TestRenderSpindleInfoAndMarkdown(t *testing.T) {
	info := &app.SpindleInfoResult{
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
	if err := renderSpindleInfoMarkdown(&md, info); err != nil {
		t.Fatalf("renderSpindleInfoMarkdown() error = %v", err)
	}
	for _, want := range []string{"# Spindle", "`https://spindle.example`", "`did:web:spindle.example`", "`tangled1.0`", "ok (HTTP 200, 18ms)"} {
		if !strings.Contains(md.String(), want) {
			t.Errorf("markdown output missing %q:\n%s", want, md.String())
		}
	}
}

func TestRenderPipelineStatusesPlainAndMarkdown(t *testing.T) {
	result := &app.PipelineStatusesResult{
		Items: []app.PipelineCommitStatus{{
			Commit: "0123456789abcdef0123456789abcdef01234567",
			State:  "failed",
			Pipeline: &app.Pipeline{
				ID:        "pipe1",
				Commit:    "0123456789abcdef0123456789abcdef01234567",
				CreatedAt: "2026-10-01T12:00:00Z",
				Workflows: []app.PipelineWorkflow{{Name: "test.yml", Status: "failed"}},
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
	if err := renderPipelineStatusesMarkdown(&md, result); err != nil {
		t.Fatalf("renderPipelineStatusesMarkdown() error = %v", err)
	}
	for _, want := range []string{"| Commit | Pipeline | State | Status | Created |", "`0123456`", "`pipe1`", "failed"} {
		if !strings.Contains(md.String(), want) {
			t.Errorf("markdown output missing %q:\n%s", want, md.String())
		}
	}
}
